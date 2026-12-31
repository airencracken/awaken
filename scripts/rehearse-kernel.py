#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Install and boot a trusted test bundle on disposable VM disks."""
import argparse
import hashlib
import json
import lzma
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


def console(cmd, unlock, timeout=150):
	log = bytearray()
	answered = False
	progress = [b"STAGE3-CHECK", b"STAGE3-EXTRACT", b"STAGE3-PASS"]
	deadline = time.monotonic() + timeout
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
				while progress and progress[0] in log[-len(part)-32:]:
					print(progress.pop(0).decode(), flush=True)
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
			print(log[-4800:].replace(TEST_KEY.encode(), b"[redacted]").decode(errors="replace"), flush=True)
	return log


def confirm(log, expected):
	lines = log.splitlines()
	for marker in expected:
		if marker not in lines:
			raise RuntimeError(f"missing guest confirmation {marker!r}")
	if b"OPENRC-PASS" in expected:
		plain = re.sub(rb"\x1b\[[0-9;]*m", b"", log)
		if re.search(rb"\[ *!! *\]", plain):
			raise RuntimeError("OpenRC reported a failed service during startup")


def vm(args, disks, extra, expected, unlock=False):
	# With HPET emulation the guest RTC update interrupt can time out
	# during OpenRC hwclock startup. Use the virtual PC's CMOS RTC directly.
	machine = "pc,hpet=off" if args.stage3 else "pc"
	cmd = [args.qemu, "-nodefaults", "-no-user-config", "-no-reboot",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-display", "none", "-serial", "stdio", "-monitor", "none", "-net", "none",
		"-accel", "tcg", "-cpu", "max", "-m", "1024", "-machine", machine]
	if args.rom_dir:
		cmd.extend(["-L", args.rom_dir])
	cmd.extend(extra)
	for image, interface in disks:
		# All files are created below the private working directory.
		cmd.extend(["-drive", f"file={image},if={interface},format=raw"])
	# The installer may encrypt a full XFS seed or verify a multi-GiB tar
	# under software emulation. Use a shorter deadline for the actual boot.
	timeout = 180
	if b"INSTALL-PASS" in expected:
		timeout = 1200 if args.stage3 else 300
	confirm(console(cmd, unlock, timeout), expected)


def storage(info, large=False):
	"""Validate every manifest field used to generate installer shell input."""
	fs = info["filesystem"]
	if fs not in ("ext4", "xfs", "btrfs"):
		raise ValueError("use ext4, xfs or btrfs for this rehearsal")
	subvol = info.get("subvolume", "")
	if not isinstance(subvol, str) or subvol and (fs != "btrfs" or any(
			part in (".", "..") or not re.fullmatch(r"[a-zA-Z0-9_@+.-]+", part) for part in subvol.split("/"))):
		raise ValueError("invalid Btrfs subvolume")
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
			f'lvm lvcreate --config "$cfg" -L {2304 if large else 448}M -n {name} {vg}',
			f'device=/dev/{lv}',
		]
	if lv or encrypted:
		setup.append('dd if=/dev/vdd of="$device" bs=1M')
	if fs_uuid:
		setup.append(f'ln -s "$device" /dev/disk/by-uuid/{fs_uuid}')
	setup.append(f'mount -t {fs} "$device" /mnt')
	if subvol:
		if "/" in subvol:
			setup.append("mkdir -p /mnt/" + subvol.rsplit("/", 1)[0])
		setup += [
			"btrfs subvolume create /mnt/" + subvol,
			"umount /mnt",
			f'mount -t btrfs -o subvol={subvol} "$device" /mnt',
		]
	return fs_uuid, " &&\n\t".join(setup)


def format_root(fs, uid, image):
	if fs == "ext4":
		return ["mke2fs", "-q", "-t", fs] + (["-U", uid] if uid else []) + [image]
	if fs == "xfs":
		return ["mkfs.xfs", "-q"] + (["-m", "uuid="+uid] if uid else []) + [image]
	if fs == "btrfs":
		return ["mkfs.btrfs", "-q"] + (["-U", uid] if uid else []) + [image]
	raise ValueError("invalid root filesystem")


def minimal_guest(tree, fs):
	# Genkernel chroots into the target and runs /usr/bin/test -x /sbin/init.
	(tree / "usr/bin/test").symlink_to("../../bin/busybox")
	write(tree / "sbin/init", f"""#!/bin/busybox sh
if [ "$$" = 1 ] && /bin/busybox grep -q ' / {fs} ro,' /proc/mounts &&
	/bin/busybox mount -t {fs} -o remount,rw none / && echo probe > /probe &&
	[ "$(/bin/busybox cat /probe)" = probe ] && /bin/busybox mount -t {fs} -o remount,ro none /; then
	echo ROOT-PASS
fi
/bin/busybox reboot -f
""")
	return """mkdir -p /mnt/bin /mnt/sbin /mnt/usr/bin /mnt/etc /mnt/dev /mnt/sys /mnt/proc /mnt/run /mnt/boot /mnt/mnt /mnt/tmp &&
	cp /bin/busybox /mnt/bin/ &&
	cp /sbin/init /mnt/sbin/ &&
	cp -a /usr/bin/test /mnt/usr/bin/"""


def unpack_stage3(source, expected, tar):
	"""Stream a verified xz file to a plain tar. Never extract paths on the host."""
	if not re.fullmatch(r"[0-9a-fA-F]{128}", expected):
		raise ValueError("supply a trusted SHA-512 digest for the stage3")
	with source.open("rb") as src:
		if hashlib.file_digest(src, "sha512").hexdigest() != expected.lower():
			raise ValueError("stage3 SHA-512 mismatch")
		src.seek(0)
		digest = hashlib.sha512()
		with lzma.LZMAFile(src, format=lzma.FORMAT_XZ) as archive, tar.open("xb") as out:
			while chunk := archive.read(1 << 20):
				if out.tell() + len(chunk) > 2 << 30:
					raise ValueError("stage3 exceeds the 2 GiB rehearsal limit")
				digest.update(chunk)
				out.write(chunk)
		return digest.hexdigest()


def stage3_guest(d, args, disks, tree, info, uid):
	# Pin a private copy so the bytes checked cannot change before decoding.
	if not args.stage3.is_file() or args.stage3.stat().st_size > 2 << 30:
		raise ValueError("use a regular stage3 file up to 2 GiB")
	copy = d / "stage3.tar.xz"
	shutil.copyfile(args.stage3, copy)
	incoming = d / "incoming"
	incoming.mkdir()
	digest = unpack_stage3(copy, args.sha512, incoming / "stage3.tar")
	drive = "/dev/vde" if len(disks) == 4 else "/dev/vdd"
	disks.append(d / "archive.raw")
	run("mke2fs", "-q", "-t", "ext4", "-d", incoming, disks[-1], "2500M")
	fs = info["filesystem"]
	opts = "defaults"
	if info.get("subvolume"):
		opts += ",subvol=" + info["subvolume"]
	(tree / "fstab").write_text(f"UUID={uid} / {fs} {opts} 0 0\n")
	write(tree / "verify.start", f"""#!/bin/sh
exec >/dev/console 2>&1
echo
echo "Checking Gentoo userspace in runlevel $RC_RUNLEVEL"
if [ "$RC_RUNLEVEL" = default ] && [ /proc/1/exe -ef /sbin/init ] &&
	[ -s /etc/gentoo-release ] && [ -s /var/db/pkg/sys-apps/openrc-[0-9]*/CONTENTS ] &&
	grep -q ' / {fs} rw,' /proc/mounts && echo probe > /probe && [ "$(cat /probe)" = probe ]; then
	cat /etc/gentoo-release
	echo OPENRC-PASS
fi
sync
/sbin/reboot -f
""")
	return f"""mkdir /media &&
	mount -t ext4 -o ro {drive} /media &&
	{{ [ ! -d /mnt/lost+found ] || rmdir /mnt/lost+found; }} &&
	echo STAGE3-CHECK &&
	awaken plan --target /mnt --stage3 /media/stage3.tar --sha512 {digest} --json &&
	echo STAGE3-EXTRACT &&
	tar -xf /media/stage3.tar --numeric-owner -C /mnt &&
	umount /media &&
	test -x /mnt/sbin/init && test -f /mnt/etc/init.d/local &&
	cp /fstab /mnt/etc/fstab &&
	cp /verify.start /mnt/etc/local.d/awaken.start &&
	echo STAGE3-PASS"""


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	for name in ("bundle", "awaken", "busybox", "firmware"):
		parser.add_argument("--" + name, type=lambda s: Path(s).resolve(strict=True), required=True)
	for name in ("lvm", "cryptsetup", "btrfs"):
		parser.add_argument("--" + name, type=lambda s: Path(s).resolve(strict=True), help="static fixture tool for the installer guest")
	parser.add_argument("--stage3", type=Path, help="trusted amd64 OpenRC stage3.tar.xz for a full userspace boot")
	parser.add_argument("--sha512", help="verified SHA-512 for the compressed stage3")
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--rom-dir")
	parser.add_argument("--bios")
	args = parser.parse_args()
	if (args.stage3 is None) != (args.sha512 is None):
		parser.error("use --stage3 and --sha512 together")
	info = json.loads((args.bundle / "awaken.json").read_text())
	try:
		fs_uuid, setup = storage(info, bool(args.stage3))
	except (ValueError, KeyError, TypeError, AttributeError) as error:
		parser.error(str(error))
	required = []
	if info.get("encrypted"):
		required.append("cryptsetup")
	if info.get("logical_volume"):
		required.append("lvm")
	if info.get("subvolume"):
		required.append("btrfs")
	for tool in required:
		if not getattr(args, tool):
			parser.error(f"supply a static --{tool} to prepare this guest")
	fs = info["filesystem"]
	mapped = info.get("logical_volume") or info.get("encrypted")
	with tempfile.TemporaryDirectory(prefix="awaken-rehearsal-") as tmp:
		d = Path(tmp)
		if "," in tmp:
			parser.error("choose a TMPDIR without commas")
		tree = d / "tree"
		for name in ("bin", "sbin", "usr/bin", "etc", "dev", "sys", "proc", "run", "boot", "mnt", "tmp"):
			(tree / name).mkdir(parents=True)
		shutil.copyfile(args.busybox, tree / "bin/busybox")
		(tree / "bin/busybox").chmod(0o755)
		root, boot, esp = (d / name for name in ("root.raw", "boot.raw", "efi.raw"))
		disks = [root, boot, esp]
		if mapped:
			# The fourth disk seeds the mapped filesystem. It is absent on reboot.
			disks.append(d / "seed.raw")
		# A mapped seed must fit inside the LV. Keep encrypted copies small in TCG.
		seed_mib = {"ext4": 80, "btrfs": 160, "xfs": 384}[fs]
		sizes = (2560, 192, 192, 2048) if args.stage3 else (512, 192, 192, seed_mib)
		for image, size in zip(disks, sizes):
			with image.open("xb") as f:
				f.truncate(size << 20)
		seed = disks[-1] if mapped else root
		if args.stage3:
			fs_uuid = fs_uuid or str(uuid.uuid4())
			try:
				populate = stage3_guest(d, args, disks, tree, info, fs_uuid)
			except (lzma.LZMAError, EOFError) as error:
				parser.error(f"invalid or truncated stage3 XZ archive ({error})")
			except ValueError as error:
				parser.error(str(error))
		else:
			populate = minimal_guest(tree, fs)
		run(*format_root(fs, fs_uuid, seed))
		for name in required:
			shutil.copyfile(getattr(args, name), tree / "bin" / name)
			(tree / "bin" / name).chmod(0o755)
		run("mke2fs", "-q", "-t", "ext4", boot)
		run("mkfs.fat", "-F", "32", esp)
		shutil.copytree(args.bundle, tree / "bundle")
		checks = [b"INSTALL-PASS"]
		if args.stage3:
			checks.append(b"STAGE3-PASS")
		if info.get("logical_volume") and info.get("encrypted"):
			checks.append(b"STACK-REJECT-PASS")
			# The same outer partition must not suffice if the LV was omitted.
			wrong = dict(info)
			del wrong["logical_volume"]
			(tree / "wrong.json").write_text(json.dumps(wrong))
		if info.get("subvolume"):
			checks.append(b"SUBVOL-REJECT-PASS")
			wrong = dict(info)
			del wrong["subvolume"]
			(tree / "top.json").write_text(json.dumps(wrong))
		shutil.copyfile(args.awaken, tree / "bin/awaken")
		(tree / "bin/awaken").chmod(0o755)
		write(tree / "init", """#!/bin/busybox sh
export PATH=/bin
bb=/bin/busybox
check_mismatch() {
	[ -f "$1" ] || return 0
	mv /bundle/awaken.json /original.json &&
	mv "$1" /bundle/awaken.json &&
	! awaken kernel install --from /bundle --target /mnt &&
	mv /original.json /bundle/awaken.json &&
	echo "$2"
}
install_guest() {
	$bb mount -t devtmpfs devtmpfs /dev &&
	$bb mount -t proc proc /proc &&
	$bb mount -t sysfs sysfs /sys &&
	$bb --install -s /bin &&
	$bb mount -t tmpfs tmpfs /run &&
	STORAGE_SETUP &&
	POPULATE_ROOT &&
	$bb mount /dev/vdb /mnt/boot &&
	$bb mkdir /mnt/boot/efi &&
	$bb mount -t vfat /dev/vdc /mnt/boot/efi &&
	check_mismatch /wrong.json STACK-REJECT-PASS &&
	check_mismatch /top.json SUBVOL-REJECT-PASS &&
	awaken kernel install --from /bundle --target /mnt --json &&
	awaken kernel install --from /bundle --target /mnt --apply &&
	! awaken kernel install --from /bundle --target /mnt --apply &&
	$bb sync && $bb umount /mnt/boot/efi && $bb umount /mnt/boot && $bb umount /mnt
}
if install_guest; then echo INSTALL-PASS; fi
$bb reboot -f
""".replace("POPULATE_ROOT", populate).replace("STORAGE_SETUP", setup))
		archive = d / "installer.cpio"
		names = [str(p.relative_to(tree)) for p in sorted(tree.rglob("*"))]
		with archive.open("xb") as f:
			run("cpio", "-o", "-H", "newc", "--null", "--owner=0:0", cwd=tree,
				input=("\0".join(names)+"\0").encode(), stdout=f)
		vm(args, [(p, "virtio") for p in disks],
			(["-bios", args.bios] if args.bios else []) + ["-kernel", args.bundle / info["boot"] / "linux", "-initrd", archive,
			"-append", "console=ttyS0,115200 rdinit=/init reboot=k panic=1"], checks)
		vm(args, [(esp, "ide"), (boot, "ide"), (root, "virtio")],
			["-bios", args.firmware, "-boot", "order=c,strict=on"],
			[b"OPENRC-PASS" if args.stage3 else b"ROOT-PASS"], unlock=info.get("encrypted", False))


if __name__ == "__main__":
	main()
