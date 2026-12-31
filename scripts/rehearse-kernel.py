#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Install and boot a trusted ext4 test bundle on disposable VM disks."""
import argparse
import json
import os
import re
import select
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import uuid


def run(*args, **kwargs):
	return subprocess.run(args, check=True, **kwargs)


def write(path, data):
	path.write_text(data)
	path.chmod(0o755)


# Only used on fresh disposable guest disks. No operator keys or prompts.
TEST_KEY = "awaken-fixture-9"


def console(cmd, unlock):
	log = bytearray()
	answered = False
	deadline = time.monotonic() + 150
	with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as guest:
		try:
			while True:
				left = deadline - time.monotonic()
				if left <= 0 or not select.select([guest.stdout], [], [], left)[0]:
					raise TimeoutError("guest timed out")
				part = os.read(guest.stdout.fileno(), 8192)
				if not part:
					break
				log.extend(part)
				if len(log) > 8 << 20:
					raise RuntimeError("guest exceeded the serial output limit")
				if TEST_KEY.encode() in log[-len(part)-len(TEST_KEY):]:
					raise RuntimeError("guest echoed the test passphrase")
				if unlock and not answered and re.search(rb"(?:enter passphrase for|please enter passphrase|unlock disk)[^\n]*:", log[-1024:], re.I):
					time.sleep(0.25)
					guest.stdin.write(TEST_KEY.encode() + b"\n")
					guest.stdin.flush()
					answered = True
			if guest.wait(timeout=max(1, deadline - time.monotonic())) or unlock and not answered:
				raise RuntimeError("QEMU failed or the expected unlock prompt was missing")
		finally:
			if guest.poll() is None:
				guest.kill()
			print(log[-2400:].replace(TEST_KEY.encode(), b"[redacted]").decode(errors="replace"), flush=True)
	return log


def vm(args, disks, extra, expected, unlock=False):
	cmd = [args.qemu, "-nodefaults", "-no-user-config", "-no-reboot",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-display", "none", "-serial", "stdio", "-monitor", "none", "-net", "none",
		"-accel", "tcg", "-cpu", "max", "-m", "1024", "-machine", "pc"]
	if args.rom_dir:
		cmd.extend(["-L", args.rom_dir])
	cmd.extend(extra)
	for image, interface in disks:
		# All files are created below the private working directory.
		cmd.extend(["-drive", f"file={image},if={interface},format=raw"])
	log = console(cmd, unlock)
	if expected not in log.splitlines():
		raise RuntimeError(f"missing guest confirmation {expected!r}")


def storage(info):
	"""Validate every manifest field used to generate installer shell input."""
	if info["filesystem"] != "ext4" or info.get("subvolume"):
		raise ValueError("use ext4 for this rehearsal")
	device = info["root_device"]
	encrypted = info.get("encrypted", False)
	lv = info.get("logical_volume", "")
	native = info.get("initramfs", "maize" if info["mode"] == "custom" else "reuse") == "maize"
	fs_uuid = None
	outer = None
	if device.startswith("UUID="):
		fs_uuid = str(uuid.UUID(device[5:]))
	elif device != "/dev/vda" or not native:
		raise ValueError("use UUID=... or /dev/vda for the test disk")
	if encrypted and native:
		outer, fs_uuid = fs_uuid, None
	elif encrypted:
		outer = str(uuid.UUID(info["luks_uuid"]))
	elif native and lv and fs_uuid:
		raise ValueError("use /dev/vda as the physical volume for Maize")
	if outer and outer == fs_uuid:
		raise ValueError("use distinct LUKS and filesystem UUIDs")
	setup = ["device=/dev/vda", "mkdir -p /dev/disk/by-uuid"]
	if encrypted:
		uid = f"--uuid {outer} " if outer else ""
		setup += [
			f"printf %s {TEST_KEY} | cryptsetup luksFormat {uid}--type luks2 --pbkdf pbkdf2 --iter-time 50 -q /dev/vda -",
			f"printf %s {TEST_KEY} | cryptsetup open --key-file - /dev/vda outer",
			"device=/dev/mapper/outer",
		]
		if outer:
			setup.append(f'ln -s /dev/vda /dev/disk/by-uuid/{outer}')
	if lv:
		if not re.fullmatch(r"[a-zA-Z0-9_+][a-zA-Z0-9_+.-]{0,126}/[a-zA-Z0-9_+][a-zA-Z0-9_+.-]{0,126}", lv):
			raise ValueError("invalid volume name")
		vg, name = lv.split("/")
		setup += [
			"""cfg='devices { filter = [ "a|^'"$device"'$|", "r|.*|" ] } activation { udev_sync = 0 udev_rules = 0 }'""",
			f'lvm vgcreate --config "$cfg" {vg} "$device"',
			f'lvm lvcreate --config "$cfg" -L 192M -n {name} {vg}',
			f'device=/dev/{lv}',
		]
	if lv or encrypted:
		setup.append('dd if=/dev/vdd of="$device" bs=1M')
	if fs_uuid:
		setup.append(f'ln -s "$device" /dev/disk/by-uuid/{fs_uuid}')
	return fs_uuid, " &&\n\t".join(setup)


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	for name in ("bundle", "awaken", "busybox", "firmware"):
		parser.add_argument("--" + name, type=lambda s: Path(s).resolve(strict=True), required=True)
	for name in ("lvm", "cryptsetup"):
		parser.add_argument("--" + name, type=lambda s: Path(s).resolve(strict=True), help="static fixture tool for the installer guest")
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--rom-dir")
	parser.add_argument("--bios")
	args = parser.parse_args()
	info = json.loads((args.bundle / "awaken.json").read_text())
	try:
		fs_uuid, setup = storage(info)
	except (ValueError, KeyError, TypeError, AttributeError) as error:
		parser.error(str(error))
	required = []
	if info.get("encrypted"):
		required.append("cryptsetup")
	if info.get("logical_volume"):
		required.append("lvm")
	for tool in required:
		if not getattr(args, tool):
			parser.error(f"supply a static --{tool} to prepare this guest")
	root_args = ["-U", fs_uuid] if fs_uuid else []
	with tempfile.TemporaryDirectory(prefix="awaken-rehearsal-") as tmp:
		d = Path(tmp)
		if "," in tmp:
			parser.error("choose a TMPDIR without commas")
		tree = d / "tree"
		for name in ("bin", "sbin", "usr/bin", "etc", "dev", "sys", "proc", "run", "boot", "mnt", "tmp"):
			(tree / name).mkdir(parents=True)
		shutil.copyfile(args.busybox, tree / "bin/busybox")
		(tree / "bin/busybox").chmod(0o755)
		# Genkernel chroots into the target and runs /usr/bin/test -x /sbin/init.
		(tree / "usr/bin/test").symlink_to("../../bin/busybox")
		write(tree / "sbin/init", """#!/bin/busybox sh
if [ "$$" = 1 ] && /bin/busybox grep -q ' / ext4 ro,' /proc/mounts &&
	/bin/busybox mount -t ext4 -o remount,rw none / && echo probe > /probe &&
	[ "$(/bin/busybox cat /probe)" = probe ] && /bin/busybox mount -t ext4 -o remount,ro none /; then
	echo ROOT-PASS
fi
/bin/busybox reboot -f
""")
		root, boot, esp = (d / name for name in ("root.raw", "boot.raw", "efi.raw"))
		disks = [root, boot, esp]
		if required:
			# The fourth disk seeds the mapped filesystem. It is absent on reboot.
			disks.append(d / "seed.raw")
		for image, size in zip(disks, (256, 192, 192, 80)):
			with image.open("xb") as f:
				f.truncate(size << 20)
		seed = disks[-1] if required else root
		run("mke2fs", "-q", "-t", "ext4", "-d", tree, *root_args, seed)
		for name in required:
			shutil.copyfile(getattr(args, name), tree / "bin" / name)
			(tree / "bin" / name).chmod(0o755)
		run("mke2fs", "-q", "-t", "ext4", boot)
		run("mkfs.fat", "-F", "32", esp)
		shutil.copytree(args.bundle, tree / "bundle")
		if info.get("logical_volume") and info.get("encrypted"):
			# The same outer partition must not suffice if the LV was omitted.
			wrong = dict(info)
			del wrong["logical_volume"]
			(tree / "wrong.json").write_text(json.dumps(wrong))
		shutil.copyfile(args.awaken, tree / "bin/awaken")
		(tree / "bin/awaken").chmod(0o755)
		write(tree / "init", """#!/bin/busybox sh
export PATH=/bin
bb=/bin/busybox
check_stack() {
	[ -f /wrong.json ] || return 0
	mv /bundle/awaken.json /original.json &&
	mv /wrong.json /bundle/awaken.json &&
	! awaken kernel install --from /bundle --target /mnt &&
	mv /original.json /bundle/awaken.json &&
	echo STACK-REJECT-PASS
}
install_guest() {
	$bb mount -t devtmpfs devtmpfs /dev &&
	$bb mount -t proc proc /proc &&
	$bb mount -t sysfs sysfs /sys &&
	$bb --install -s /bin &&
	$bb mount -t tmpfs tmpfs /run &&
	STORAGE_SETUP &&
	$bb mount "$device" /mnt &&
	$bb mount /dev/vdb /mnt/boot &&
	$bb mkdir /mnt/boot/efi &&
	$bb mount -t vfat /dev/vdc /mnt/boot/efi &&
	check_stack &&
	awaken kernel install --from /bundle --target /mnt --json &&
	awaken kernel install --from /bundle --target /mnt --apply &&
	! awaken kernel install --from /bundle --target /mnt --apply &&
	$bb sync && $bb umount /mnt/boot/efi && $bb umount /mnt/boot && $bb umount /mnt
}
if install_guest; then echo INSTALL-PASS; fi
$bb reboot -f
""".replace("STORAGE_SETUP", setup))
		archive = d / "installer.cpio"
		names = [str(p.relative_to(tree)) for p in sorted(tree.rglob("*"))]
		with archive.open("xb") as f:
			run("cpio", "-o", "-H", "newc", "--null", "--owner=0:0", cwd=tree,
				input=("\0".join(names)+"\0").encode(), stdout=f)
		vm(args, [(p, "virtio") for p in disks],
			(["-bios", args.bios] if args.bios else []) + ["-kernel", args.bundle / info["boot"] / "linux", "-initrd", archive,
			"-append", "console=ttyS0,115200 rdinit=/init reboot=k panic=1"], b"INSTALL-PASS")
		vm(args, [(esp, "ide"), (boot, "ide"), (root, "virtio")],
			["-bios", args.firmware, "-boot", "order=c,strict=on"], b"ROOT-PASS", unlock=info.get("encrypted", False))


if __name__ == "__main__":
	main()
