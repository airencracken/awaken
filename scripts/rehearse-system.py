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

cloud = runpy.run_path(str(Path(__file__).with_name("rehearse-cloud.py")))


def login(port, d, report):
	machine = report["machine"]
	key = d / "login"
	known = d / "known"
	user = machine["user"]
	check = """hostname && id -un && cat /proc/1/comm &&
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
	expected = [machine["hostname"], user, "systemd" if manager == "systemd" else "init",
		machine["filesystem"]+" /"+machine.get("subvolume", ""), "ext4", "vfat"]
	if result.stdout.splitlines() != expected:
		raise RuntimeError("wrong hostname, user, PID 1, or mount layout")
	for account, identity in [(user, d / "wrong"), ("root", key)]:
		probe = cloud["ssh"](port, account, identity, known, "true")
		if probe.returncode != 255 or "Permission denied" not in probe.stderr:
			raise RuntimeError("could not verify rejection of unauthorized SSH login")
	return True


def boot(args, d, report, secret):
	console, guest = socket.socketpair()
	with console, guest:
		boot_serial(args, d, report, secret, console, guest)


def boot_serial(args, d, report, secret, console, guest):
	console.setblocking(False)
	log = b""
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
				if secret:
					if re.search(rb"(?:enter passphrase for|please enter passphrase|unlock disk)[^\n]*:", log[-1024:], re.I):
						console.sendall(secret.encode()+b"\n")
						secret = ""
					continue
				if b"Starting local" not in log and b"Multi-User System" not in log:
					continue
				if b"Failed to set the system clock" in log or b"System cannot boot:" in log:
					raise RuntimeError("guest reported a clock or machine identity failure")
				if login(port, d, report):
					return
			raise RuntimeError("guest did not complete SSH login. Check the console and virtio network drivers")
		finally:
			if vm.poll() is None:
				try:
					vm.communicate(b'{"execute":"quit"}\n', timeout=10)
				except (BrokenPipeError, subprocess.TimeoutExpired):
					vm.kill()


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	for name in ("awaken", "profile", "kernel", "busybox", "firmware", "stage3", "sha512", "bundle"):
		parser.add_argument("--"+name, required=True)
	for name in ("bios", "rom-dir", "cryptsetup", "lvm", "btrfs", "arise", "repository", "binpkgs"):
		parser.add_argument("--"+name)
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--kvm", action="store_true")
	parser.add_argument("--package", action="append", default=[])
	args = parser.parse_args()
	with tempfile.TemporaryDirectory(prefix="awaken-system-") as tmp:
		d = Path(tmp).absolute()
		if "," in str(d) or "\n" in str(d):
			parser.error("choose a TMPDIR without commas or newlines")
		for name in ("login", "wrong"):
			subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", d/name], check=True)
		cmd = [args.awaken, "provision", "--disk-size", "8GiB", "--json",
			"--authorized-key", d/"login.pub", "--output", d/"disk.raw"]
		for name in ("profile", "kernel", "busybox", "stage3", "sha512", "bundle", "bios", "rom_dir",
				"cryptsetup", "lvm", "btrfs", "arise", "repository", "binpkgs", "qemu"):
			if value := getattr(args, name):
				cmd.extend(["--"+name.replace("_", "-"), value])
		if args.kvm:
			cmd.append("--kvm")
		for package in args.package:
			cmd.extend(["--package", package])
		preview = json.loads(subprocess.check_output(cmd))
		if preview["verified"] or (d/"disk.raw").exists():
			raise RuntimeError("preview changed the target")
		secret = ""
		if preview["system"]["machine"]["storage"].startswith("luks"):
			secret = secrets.token_hex(16)
			with os.fdopen(os.open(d/"secret", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
				f.write(secret)
			cmd.extend(["--key-file", d/"secret"])
		result = json.loads(subprocess.check_output(cmd+["--apply"]))
		if not result["verified"] or result["system"] != preview["system"]:
			raise RuntimeError("verification or review mismatch")
		boot(args, d, result["system"], secret)
		print("PASS", result["system"]["machine"]["init"], "UEFI, mounts, SSH, and access checks")


if __name__ == "__main__":
	main()
