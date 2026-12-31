#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Install and boot a trusted plain ext4 test bundle on disposable VM disks."""
import argparse
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import uuid


def run(*args, **kwargs):
	return subprocess.run(args, check=True, **kwargs)


def write(path, data):
	path.write_text(data)
	path.chmod(0o755)


def vm(args, disks, extra, expected):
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
	try:
		result = run(*cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=90)
	except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
		print((error.stdout or b"")[-1800:].decode(errors="replace"))
		raise
	print(result.stdout[-1600:].decode(errors="replace"), flush=True)
	if expected not in result.stdout.splitlines():
		raise RuntimeError(f"missing guest confirmation {expected!r}")


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	for name in ("bundle", "awaken", "busybox", "firmware"):
		parser.add_argument("--" + name, type=lambda s: Path(s).resolve(strict=True), required=True)
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--rom-dir")
	parser.add_argument("--bios")
	args = parser.parse_args()
	info = json.loads((args.bundle / "awaken.json").read_text())
	root_args = []
	setup = ""
	if info["root_device"].startswith("UUID="):
		id_ = str(uuid.UUID(info["root_device"][5:]))
		root_args = ["-U", id_]
		# The small installer has devtmpfs and no udev.
		setup = f"$bb mkdir -p /dev/disk/by-uuid && $bb ln -s /dev/vda /dev/disk/by-uuid/{id_} &&"
	elif info["root_device"] != "/dev/vda":
		parser.error("use UUID=... or /dev/vda for root")
	if info["filesystem"] != "ext4" or info.get("encrypted") or info.get("logical_volume"):
		parser.error("use a plain ext4 bundle built with --serial and --require-built-in VIRTIO_PCI")
	with tempfile.TemporaryDirectory(prefix="awaken-rehearsal-") as tmp:
		d = Path(tmp)
		if "," in tmp:
			parser.error("choose a TMPDIR without commas")
		tree = d / "tree"
		for name in ("bin", "sbin", "usr/bin", "etc", "dev", "sys", "proc", "run", "boot", "mnt"):
			(tree / name).mkdir(parents=True)
		shutil.copyfile(args.busybox, tree / "bin/busybox")
		(tree / "bin/busybox").chmod(0o755)
		# Genkernel chroots into the target and runs /usr/bin/test -x /sbin/init.
		(tree / "usr/bin/test").symlink_to("../../bin/busybox")
		write(tree / "sbin/init", """#!/bin/busybox sh
if [ "$$" = 1 ] && /bin/busybox grep -q ' / ext4 ro,' /proc/mounts &&
	/bin/busybox mount -t ext4 -o remount,rw /dev/vda / && echo probe > /probe &&
	[ "$(/bin/busybox cat /probe)" = probe ] && /bin/busybox mount -t ext4 -o remount,ro /dev/vda /; then
	echo ROOT-PASS
fi
/bin/busybox reboot -f
""")
		root, boot, esp = (d / name for name in ("root.raw", "boot.raw", "efi.raw"))
		for image in (root, boot, esp):
			with image.open("xb") as f:
				f.truncate(192 << 20)
		run("mke2fs", "-q", "-t", "ext4", "-d", tree, *root_args, root)
		run("mke2fs", "-q", "-t", "ext4", boot)
		run("mkfs.fat", "-F", "32", esp)
		shutil.copytree(args.bundle, tree / "bundle")
		shutil.copyfile(args.awaken, tree / "bin/awaken")
		(tree / "bin/awaken").chmod(0o755)
		write(tree / "init", """#!/bin/busybox sh
export PATH=/bin
bb=/bin/busybox
install_guest() {
	$bb mount -t devtmpfs devtmpfs /dev &&
	$bb mount -t proc proc /proc &&
	$bb mount -t sysfs sysfs /sys &&
	UUID_SETUP
	$bb mount /dev/vda /mnt &&
	$bb mount /dev/vdb /mnt/boot &&
	$bb mkdir /mnt/boot/efi &&
	$bb mount -t vfat /dev/vdc /mnt/boot/efi &&
	awaken kernel install --from /bundle --target /mnt --json &&
	awaken kernel install --from /bundle --target /mnt --apply &&
	! awaken kernel install --from /bundle --target /mnt --apply &&
	$bb sync && $bb umount /mnt/boot/efi && $bb umount /mnt/boot && $bb umount /mnt
}
if install_guest; then echo INSTALL-PASS; fi
$bb reboot -f
""".replace("UUID_SETUP", setup))
		archive = d / "installer.cpio"
		names = [str(p.relative_to(tree)) for p in sorted(tree.rglob("*"))]
		with archive.open("xb") as f:
			run("cpio", "-o", "-H", "newc", "--null", "--owner=0:0", cwd=tree,
				input=("\0".join(names)+"\0").encode(), stdout=f)
		vm(args, [(p, "virtio") for p in (root, boot, esp)],
			(["-bios", args.bios] if args.bios else []) + ["-kernel", args.bundle / info["boot"] / "linux", "-initrd", archive,
			"-append", "console=ttyS0,115200 rdinit=/init reboot=k panic=1"], b"INSTALL-PASS")
		vm(args, [(esp, "ide"), (boot, "ide"), (root, "virtio")],
			["-bios", args.firmware, "-boot", "order=c,strict=on"], b"ROOT-PASS")


if __name__ == "__main__":
	main()
