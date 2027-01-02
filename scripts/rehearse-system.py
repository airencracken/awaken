#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Build a disposable Gentoo image, boot through UEFI, and test SSH over loopback."""
import argparse
import json
import os
from pathlib import Path
import re
import runpy
import secrets
import select
import shlex
import socket
import subprocess
import tempfile
import time
import uuid

cloud = runpy.run_path(str(Path(__file__).with_name("rehearse-cloud.py")))
interrupted = runpy.run_path(str(Path(__file__).with_name("interrupted.py")))


def login(port, d, report):
	machine = report["machine"]
	key = d / "login"
	known = d / "known"
	user = machine["user"]
	check = """hostname && id -un && cat /proc/1/comm && uname -r &&
findmnt -nro FSTYPE,FSROOT / && findmnt -nro FSTYPE /boot && findmnt -nro FSTYPE /boot/efi &&
test ! -e /var/cache/binpkgs/.arise-recovery && test ! -e /run/arise && test ! -e /var/db/repos/gentoo &&
test ! -e /dev/vdb && test -s /etc/gentoo-release"""
	for package in report.get("packages", []):
		check += " && grep -Fxq -- " + shlex.quote(package) + " /var/lib/portage/world"
	manager = machine.get("init", "openrc")
	if manager == "systemd":
		check += """ && test -s /etc/machine-id &&
systemctl is-active -q sshd && systemctl is-active -q systemd-networkd &&
systemctl is-active -q systemd-resolved && test -e /etc/resolv.conf"""
	result = cloud["ssh"](port, user, key, known, check)
	if result.returncode == 255:
		return False
	result.check_returncode()
	expected = [machine["hostname"], user, "systemd" if manager == "systemd" else "init", report["boot"]["release"],
		machine["filesystem"]+" /"+machine.get("subvolume", ""), "ext4", "vfat"]
	if result.stdout.splitlines() != expected:
		raise RuntimeError("wrong hostname, user, PID 1, kernel release, or mount layout")
	for account, identity in [(user, d / "wrong"), ("root", key)]:
		probe = cloud["ssh"](port, account, identity, known, "true")
		if probe.returncode != 255 or "Permission denied" not in probe.stderr:
			raise RuntimeError("could not verify rejection of unauthorized SSH login")
	return True


def boot(args, d, report, secret):
	console, guest = socket.socketpair()
	with console, guest:
		boot_serial(args, d, report, secret, console, guest)


def unlock(console, passphrase):
	# cryptsetup can flush input while switching off echo after the prompt.
	# Match the kernel rehearsal and let the serial terminal settle first.
	time.sleep(0.25)
	console.sendall(passphrase+b"\n")


def boot_serial(args, d, report, secret, console, guest):
	console.setblocking(False)
	log = b""
	passphrase = secret.encode()
	waiting = bool(passphrase)
	milestone = "waiting for the disk unlock prompt" if waiting else "waiting for the init system"
	cmd = [args.qemu, "-nodefaults", "-no-user-config", "-no-reboot", "-S", "-qmp", "stdio",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-display", "none", "-chardev", f"socket,id=tty,fd={guest.fileno()}", "-serial", "chardev:tty", "-monitor", "none",
		"-accel", "kvm" if args.kvm else "tcg", "-cpu", "host" if args.kvm else "max",
		"-m", "2048", "-machine", "pc,hpet=off", "-bios", args.firmware, "-boot", "order=c,strict=on",
		"-drive", f"file={d/'disk.raw'},if=virtio,format=raw,snapshot=on",
		"-netdev", "user,id=nic,restrict=on,hostfwd=tcp:127.0.0.1:0-:22",
		"-device", "virtio-net-pci,netdev=nic,romfile="]
	if args.rom_dir:
		cmd += ["-L", args.rom_dir]
	with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, pass_fds=(guest.fileno(),)) as vm:
		guest.close()
		try:
			port = cloud["start"](vm)
			end = time.monotonic() + 240
			while vm.poll() is None and time.monotonic() < end:
				if select.select([console], [], [], 1)[0]:
					chunk = console.recv(1 << 16)
					if not chunk:
						raise RuntimeError("serial console closed before verification")
					log += chunk
				if len(log) > 2 << 20:
					raise RuntimeError("excessive guest output")
				if passphrase and passphrase in log:
					raise RuntimeError("guest echoed the disposable disk passphrase")
				if waiting:
					if re.search(rb"(?:enter passphrase for|please enter passphrase|unlock disk)[^\n]*:", log[-1024:], re.I):
						unlock(console, passphrase)
						waiting = False
						milestone = "waiting for the init system after sending the disk passphrase"
					continue
				if b"Starting local" not in log and b"Multi-User System" not in log:
					continue
				if b"Failed to set the system clock" in log or b"System cannot boot:" in log:
					raise RuntimeError("guest reported a clock or machine identity failure")
				milestone = "waiting for SSH after startup"
				if login(port, d, report):
					return
			raise RuntimeError(f"boot verification stopped while {milestone}")
		finally:
			if vm.poll() is None:
				try:
					vm.communicate(b'{"execute":"quit"}\n', timeout=10)
				except (BrokenPipeError, subprocess.TimeoutExpired):
					vm.kill()


def stage_command(args, bundle, machine):
	if (machine["kernel"], machine["initramfs"]) != ("custom", "maize"):
		raise ValueError("fresh builds require a custom Maize profile, or supply --bundle")
	stack = machine["storage"]
	if stack not in ("plain", "luks", "luks-lvm"):
		raise ValueError("fresh builds support plain, luks, or luks-lvm storage")
	fs = machine["filesystem"]
	cmd = [args.awaken, "kernel", "stage", "--apply", "--serial", "--output", bundle,
		"--kernel-tree", args.kernel_tree, "--config", args.config, "--busybox", args.busybox,
		"--fs", fs, "--device", "UUID="+str(uuid.uuid4()), "--jobs", str(args.jobs)]
	for symbol in ("EFI_PARTITION", "VIRTIO_NET", "VIRTIO_PCI", "VIRTIO_BLK", "EXT4_FS", "VFAT_FS",
			{"ext4": "EXT4_FS_POSIX_ACL", "xfs": "XFS_POSIX_ACL", "btrfs": "BTRFS_FS_POSIX_ACL"}[fs]):
		cmd.extend(["--require-built-in", symbol])
	if args.grub_dir:
		cmd.extend(["--grub-dir", args.grub_dir])
	if machine.get("subvolume"):
		cmd.extend(["--subvol", machine["subvolume"]])
	if stack.startswith("luks"):
		if not args.cryptsetup:
			raise ValueError("encrypted builds require --cryptsetup")
		cmd.extend(["--cryptsetup", args.cryptsetup])
	if stack == "luks-lvm":
		if not args.lvm:
			raise ValueError("encrypted LVM builds require --lvm")
		cmd.extend(["--lvm", args.lvm, "--lv", machine.get("lv") or "vg0/root"])
	return cmd


def rehearse(args):
	with tempfile.TemporaryDirectory(prefix="awaken-system-") as tmp:
		d = Path(tmp).absolute()
		if "," in str(d) or "\n" in str(d):
			raise ValueError("choose a TMPDIR without commas or newlines")
		bundle = args.bundle
		if args.kernel_tree:
			bundle = d / "bundle"
			guide = subprocess.check_output([args.awaken, "guide", "--profile", args.profile,
				"--disk-size", "8GiB", "--json"])
			machine = json.loads(guide)["machine"]
			if (machine["login"], machine["loader"]) != ("ssh", "grub-efi"):
				raise ValueError("choose a GRUB UEFI profile with SSH login")
			subprocess.run(stage_command(args, bundle, machine), check=True)
		kernel = args.kernel
		if not kernel:
			# Use the freshly compiled kernel for both installation guests too.
			kernel, = bundle.glob("boot/awaken-*/linux")
		for name in ("login", "wrong"):
			subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", d/name], check=True)
		cmd = [args.awaken, "provision", "--disk-size", "8GiB", "--json",
			"--kernel", kernel, "--bundle", bundle, "--authorized-key", d/"login.pub", "--output", d/"disk.raw"]
		for name in ("profile", "busybox", "stage3", "sha512", "bios", "rom_dir",
				"cryptsetup", "lvm", "btrfs", "arise", "repository", "binpkgs", "qemu"):
			if name == "arise" and args.interrupt and not args.package:
				continue
			if value := getattr(args, name):
				cmd.extend(["--"+name.replace("_", "-"), value])
		if args.kvm:
			cmd.append("--kvm")
		for package in args.package:
			cmd.extend(["--package", package])
		preview = json.loads(subprocess.check_output(cmd))
		if args.interrupt:
			interrupted["settings"](preview["system"])
		if preview["verified"] or (d/"disk.raw").exists():
			raise RuntimeError("preview changed the target")
		secret = ""
		if preview["system"]["machine"]["storage"].startswith("luks"):
			secret = secrets.token_hex(16)
			with os.fdopen(os.open(d/"secret", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
				f.write(secret)
			cmd.extend(["--key-file", d/"secret"])
		print("Installing and verifying the disposable disk", flush=True)
		result = json.loads(subprocess.check_output(cmd+["--apply"]))
		if not result["verified"] or result["system"] != preview["system"]:
			raise RuntimeError("verification or review mismatch")
		if args.interrupt:
			interrupted["rehearse"](args, d, kernel, bundle, result["system"])
		print("Booting through UEFI and checking SSH login", flush=True)
		boot(args, d, result["system"], secret)
		system = result["system"]
		print("PASS", system["machine"]["init"], system["boot"]["release"],
			"UEFI, mounts, SSH, and access checks", flush=True)


def main(argv=None, run=rehearse):
	parser = argparse.ArgumentParser(description=__doc__)
	for name in ("awaken", "profile", "busybox", "firmware", "stage3", "sha512"):
		parser.add_argument("--"+name, required=True)
	source = parser.add_mutually_exclusive_group(required=True)
	source.add_argument("--bundle", help="existing staged boot tree, requires --kernel")
	source.add_argument("--kernel-tree", help="trusted sources for a clean custom Maize build per run")
	parser.add_argument("--kernel", help="installer kernel (defaults to the fresh build)")
	parser.add_argument("--jobs", type=int, default=1)
	parser.add_argument("--repeat", type=int, default=1, help="independent runs with fresh builds")
	for name in ("config", "grub-dir", "bios", "rom-dir", "cryptsetup", "lvm", "btrfs", "arise", "repository", "binpkgs"):
		parser.add_argument("--"+name)
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--kvm", action="store_true")
	parser.add_argument("--interrupt", action="store_true", help="rehearse a broken LUKS-LVM XFS installation before first boot")
	parser.add_argument("--maize", default="maize", help="static Maize for --interrupt")
	parser.add_argument("--package", action="append", default=[])
	args = parser.parse_args(argv)
	if args.interrupt and not (args.arise and args.cryptsetup and args.lvm):
		parser.error("--interrupt requires --arise, --cryptsetup, and --lvm")
	if args.bundle and (not args.kernel or args.config or args.grub_dir or args.repeat != 1):
		parser.error("use --bundle with --kernel for one run, or --kernel-tree and --config to rebuild")
	if args.kernel_tree and not args.config:
		parser.error("--kernel-tree requires --config")
	if args.repeat < 1:
		parser.error("--repeat must be positive")
	for index in range(args.repeat):
		print(f"Rehearsal {index+1} of {args.repeat}", flush=True)
		run(args)


if __name__ == "__main__":
	main()
