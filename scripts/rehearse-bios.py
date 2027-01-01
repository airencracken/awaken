#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Boot a planned legacy BIOS disk in QEMU. Only creates disposable disk images."""
import argparse
import json
from pathlib import Path
import runpy
import shutil
import struct
import subprocess
import tempfile

lab = runpy.run_path(str(Path(__file__).with_name("rehearse-kernel.py")))
MIB = 1 << 20


def run(*args, **kwargs):
	return subprocess.run(args, check=True, **kwargs)


def embed(disk, modules, core, first, limit):
	"""Place GRUB i386-pc's contiguous core in a new fixture only."""
	boot = bytearray((modules / "boot.img").read_bytes())
	data = bytearray(core.read_bytes())
	sectors = (len(data) + 511) // 512
	if (len(boot) != 512 or boot[510:] != b"\x55\xaa" or sectors < 2
			or struct.unpack_from("<Q", boot, 92)[0] != 1
			or struct.unpack_from("<Q", data, 500)[0] != 2
			or first < 1 or first + sectors > limit):
		raise ValueError("unexpected GRUB BIOS image or insufficient embedding space")
	# GRUB boot.img points at diskboot.img. Its final block list entry
	# loads the remaining sectors at segment 0x820. Keep the disk ID and MBR.
	struct.pack_into("<Q", boot, 92, first)
	struct.pack_into("<QHH", data, 500, first + 1, sectors - 1, 0x820)
	disk.seek(0)
	disk.write(boot[:440])
	disk.seek(first * 512)
	disk.write(data)


def initramfs(args, d, boot, fmt, root):
	tree = d / "tree"
	for name in ("bin", "sys", "proc", "dev", "mnt"):
		(tree / name).mkdir(parents=True)
	for source, name in ((args.busybox, "busybox"), (args.awaken, "awaken")):
		shutil.copyfile(source, tree / "bin" / name)
		(tree / "bin" / name).chmod(0o755)
	lab["write"](tree / "init", f"""#!/bin/busybox sh
export PATH=/bin
bb=/bin/busybox
$bb mount -n -t devtmpfs devtmpfs /dev &&
$bb mount -n -t proc proc /proc &&
$bb mount -n -t sysfs sysfs /sys &&
awaken disks --disk /dev/vda --probe --json >/review &&
$bb grep -Fq '"format":"{fmt}"' /review &&
$bb mount -n -t ext4 -o ro /dev/vda{root} /mnt &&
$bb grep -qx {fmt} /mnt/fixture &&
echo && echo BIOS-{fmt}-PASS
$bb reboot -f
""")
	pack(tree, boot / "initrd")


def pack(tree, image):
	with image.open("xb") as archive:
		names = [str(p.relative_to(tree)) for p in sorted(tree.rglob("*"))]
		run("cpio", "-o", "-H", "newc", "--null", "--owner=0:0", cwd=tree,
			input=("\0".join(names)+"\0").encode(), stdout=archive)


def install_extlinux(args, d, image, fmt):
	code = (args.mbr_dir / ("mbr.bin" if fmt == "mbr" else "gptmbr.bin")).read_bytes()
	if not 0 < len(code) <= 440:
		raise ValueError("unexpected MBR code size")
	with image.open("r+b") as f:
		f.write(code)
	# Only the setup guest installs the boot sector. The next guest
	# must boot from the disk without kernel or initrd arguments.
	tree = d / "setup"
	for name in ("bin", "lib64", "sys", "dev", "mnt", "proc", "etc", "tmp"):
		(tree / name).mkdir(parents=True)
	for source, name in ((args.extlinux, "bin/extlinux"), (args.busybox, "bin/busybox"),
			(args.libc, "lib64/libc.so.6"), (args.ldso, "lib64/ld-linux-x86-64.so.2")):
		shutil.copyfile(source, tree / name)
		(tree / name).chmod(0o755)
	(tree / "etc/mtab").symlink_to("/proc/mounts")
	lab["write"](tree / "init", """#!/bin/busybox sh
export PATH=/bin LD_LIBRARY_PATH=/lib64
/bin/busybox --install -s /bin &&
mount -t devtmpfs devtmpfs /dev &&
mount -t proc proc /proc &&
mount -t sysfs sysfs /sys &&
mount -t ext4 /dev/vda1 /mnt &&
# mke2fs -d can create sparse files. Syslinux 6.04 failed to read
# a sparse initrd in this fixture. Stream both files into new extents.
cat /mnt/linux > /mnt/expanded && mv /mnt/expanded /mnt/linux &&
cat /mnt/initrd > /mnt/expanded && mv /mnt/expanded /mnt/initrd &&
extlinux --install /mnt &&
umount /mnt && sync &&
echo EXTLINUX-SETUP-PASS
/bin/busybox reboot -f
""")
	setup = d / "setup.cpio"
	pack(tree, setup)
	lab["vm"](args, [image], ["-bios", args.bios, "-kernel", args.kernel, "-initrd", setup,
		"-append", "console=ttyS0,115200 loglevel=4 rdinit=/init reboot=k panic=1"], [b"EXTLINUX-SETUP-PASS"])


def install_grub(args, d, image, fmt, boot, parts):
	cfg = d / "grub.cfg"
	mod = "msdos" if fmt == "mbr" else "gpt"
	cfg.write_text(f"""serial --speed=115200
terminal_output serial
set root=(hd0,{mod}{boot})
linux /linux console=ttyS0,115200 loglevel=4 rdinit=/init reboot=k panic=1
initrd /initrd
boot
""")
	core = d / "core.img"
	run("grub-mkimage", "-d", args.modules, "-O", "i386-pc", "-o", core, "-c", cfg, "-p", "/grub",
		"biosdisk", "part_"+mod, "ext2", "linux", "serial", "terminal", "normal", "boot")
	first = 1 if fmt == "mbr" else parts[0]["start_mib"] * 2048
	with image.open("r+b") as f:
		embed(f, args.modules, core, first, parts[-2]["start_mib"] * 2048)


def rehearse(args, d, fmt):
	layout = json.loads(run(args.awaken, "guide", "--batch", "--user", "tester", "--hostname", "guest",
		"--loader", "extlinux" if args.extlinux else "grub-bios", "--table", fmt, "--storage", "plain", "--fs", "ext4",
		"--disk-size", "8GiB", "--json", stdout=subprocess.PIPE).stdout)["layout"]
	parts = layout["partitions"]
	boot, root = len(parts)-1, len(parts)
	if layout["table"] != fmt or root != (2 if args.extlinux or fmt == "mbr" else 3):
		raise ValueError("unexpected BIOS layout")
	image = d / "disk.raw"
	with image.open("xb") as f:
		f.truncate(layout["disk_mib"] * MIB)
	table = "label: " + ("dos" if fmt == "mbr" else "gpt") + "\n"
	for p in parts:
		kind = "21686148-6449-6e6f-744e-656564454649" if p["type"] == "bios-boot" else "L"
		flags = ",bootable" if p.get("active") else ""
		if p.get("legacy_bios_bootable"):
			flags = ",attrs=LegacyBIOSBootable"
		table += f"start={p['start_mib']*2048},size={p['size_mib']*2048},type={kind}{flags}\n"
	run("sfdisk", "--quiet", "--no-reread", "--no-tell-kernel", image, input=table, text=True)
	bootdir = d / "boot"
	bootdir.mkdir()
	shutil.copyfile(args.kernel, bootdir / "linux")
	initramfs(args, d, bootdir, fmt, root)
	if args.extlinux:
		shutil.copyfile(args.ldlinux, bootdir / "ldlinux.c32")
		(bootdir / "extlinux.conf").write_text("""SERIAL 0 115200
DEFAULT awaken
PROMPT 0
LABEL awaken
  LINUX /linux
  INITRD /initrd
  APPEND console=ttyS0,115200 loglevel=4 rdinit=/init reboot=k panic=1
""")
	rootdir = d / "root"
	rootdir.mkdir()
	(rootdir / "fixture").write_text(fmt+"\n")
	for p, source in zip(parts[-2:], (bootdir, rootdir)):
		options = ["-O", "^64bit,^metadata_csum"] if args.extlinux and source == bootdir else []
		run("mke2fs", *options, "-q", "-F", "-t", "ext4", "-b", "4096", "-E", f"offset={p['start_mib']*MIB}",
			"-d", source, image, str(p["size_mib"] * 256))
	if args.extlinux:
		install_extlinux(args, d, image, fmt)
	else:
		install_grub(args, d, image, fmt, boot, parts)
	run(args.awaken, "disks", "--image", image)
	lab["vm"](args, [image], ["-bios", args.bios, "-boot", "order=c,strict=on"], [f"BIOS-{fmt}-PASS".encode()])


if __name__ == "__main__":
	parser = argparse.ArgumentParser(description=__doc__)
	for opt in ("awaken", "kernel", "busybox", "bios"):
		parser.add_argument("--"+opt, type=Path, required=True)
	loader = parser.add_mutually_exclusive_group(required=True)
	loader.add_argument("--modules", type=Path, help="GRUB i386-pc module directory")
	loader.add_argument("--extlinux", type=Path, help="Extlinux installer for the setup guest")
	for opt in ("ldlinux", "mbr-dir", "libc", "ldso"):
		parser.add_argument("--"+opt, type=Path)
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--rom-dir", type=Path)
	parser.add_argument("--kvm", action="store_true")
	args = parser.parse_args()
	if args.extlinux and not all((args.ldlinux, args.mbr_dir, args.libc, args.ldso)):
		parser.error("Extlinux needs --ldlinux, --mbr-dir, --libc and --ldso")
	args.stage3 = False
	for fmt in ("mbr", "gpt"):
		with tempfile.TemporaryDirectory(prefix="awaken-bios-") as tmp:
			if "," in tmp or "\n" in tmp:
				parser.error("choose a TMPDIR without commas or newlines")
			rehearse(args, Path(tmp), fmt)
