#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Rehearse a trusted Gentoo install in QEMU or export a tested UEFI disk and stage4."""
import argparse
import base64
import ctypes
import hashlib
import json
import lzma
import os
import re
import select
from pathlib import Path
import shutil
import subprocess
import tarfile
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
			status = guest.wait(timeout=max(1, deadline - time.monotonic()))
			if status:
				raise RuntimeError(f"QEMU exited with status {status}")
			if unlock and not answered:
				raise RuntimeError("the expected unlock prompt was missing")
		finally:
			if guest.poll() is None:
				guest.kill()
			print(log[-4800:].replace(TEST_KEY.encode(), b"[redacted]").decode(errors="replace"), flush=True)
	return log


def confirm(log, expected):
	lines = log.splitlines()
	for marker in expected:
		# printk can interleave a timestamped message between a shell
		# write and its newline. Still require the whole marker at column 0.
		if marker not in lines and not any(
				line.startswith(marker) and re.match(rb"\[ *\d+\.\d{6}\] ", line[len(marker):])
				for line in lines):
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
		"-accel", "kvm" if args.kvm else "tcg", "-cpu", "host" if args.kvm else "max", "-m", "1024", "-machine", machine]
	if args.rom_dir:
		cmd.extend(["-L", args.rom_dir])
	cmd.extend(extra)
	for image in disks:
		# All files are created below the private working directory.
		fmt = "qcow2" if image.suffix == ".qcow2" else "raw"
		cmd.extend(["-drive", f"file={image},if=virtio,format={fmt}"])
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
	setup = ["device=/dev/vda"]
	if encrypted:
		uid = f"--uuid {outer} " if outer else ""
		setup += [
			f"printf %s {TEST_KEY} | cryptsetup luksFormat {uid}--type luks2 --pbkdf pbkdf2 --iter-time 50 -q /dev/vda -",
			f"printf %s {TEST_KEY} | cryptsetup open --key-file - /dev/vda outer",
			"device=/dev/mapper/outer",
		]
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


def check_mapped_root(tree, info):
	"""Exercise the guide against the live guest stack before writing the root."""
	lv = info.get("logical_volume")
	kind = "luks" if info.get("encrypted") else "lvm"
	if lv and kind == "luks":
		kind = "luks-lvm"
	machine = dict(schema="awaken.machine/v1", user="tester", hostname="guest", storage=kind,
		network="offline", login="console", loader="grub-efi", filesystem=info["filesystem"],
		kernel=info["mode"], initramfs=info["initramfs"], session="console",
		subvolume=info.get("subvolume", ""))
	if lv:
		machine["lv"] = lv
	(tree / "storage.json").write_text(json.dumps(machine))
	wrong = dict(machine)
	if lv:
		wrong["lv"] = "wrong/root" if lv != "wrong/root" else "other/root"
	else:
		wrong["storage"] = "plain"
	(tree / "mismatch.json").write_text(json.dumps(wrong))
	expected = "crypto_LUKS" if info.get("encrypted") else "LVM2_member"
	return f"""{{ [ ! -d /mnt/lost+found ] || rmdir /mnt/lost+found; }} &&
	test ! -e /dev/disk/by-uuid &&
	awaken disks --disk /dev/vda --probe --json >/disks.json &&
	grep -Fq '"formats":["{expected}"]' /disks.json &&
	! awaken guide --disk /dev/vda --profile /storage.json --save /blocked.json --json >/blocked.out &&
	grep -q '"blocked":true' /blocked.out && test ! -e /blocked.json &&
	echo DISK-REJECT-PASS &&
	! awaken guide --profile /mismatch.json --target /mnt --json >/mismatch.out &&
	grep -q storage_layers /mismatch.out &&
	{{ awaken guide --profile /storage.json --target /mnt --json >/run/stack.json || {{ cat /run/stack.json; return 1; }}; }} &&
	grep -q '"filesystem_uuid":"' /run/stack.json &&
	echo GUIDE-STACK-PASS"""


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


def fstab(info, uid, boot_id, esp_id):
	opts = "defaults"
	if info.get("subvolume"):
		opts += ",subvol=" + info["subvolume"]
	return (f"UUID={uid} / {info['filesystem']} {opts} 0 0\n"
		f"UUID={boot_id} /boot ext4 defaults 0 0\n"
		f"UUID={esp_id} /boot/efi vfat umask=0077 0 0\n")


def package_name(value):
	# Only unqualified category/package targets with a literal world entry.
	if (not re.fullmatch(r"[A-Za-z0-9_+][A-Za-z0-9_+.-]*/[A-Za-z0-9_+][A-Za-z0-9_+-]*", value)
			or re.search(r"-[0-9]+[a-z]?(?:_(?:alpha|beta|pre|rc|p)[0-9]*)*(?:-r[0-9]+)?$", value)):
		raise argparse.ArgumentTypeError("use an unversioned category/package name")
	return value


def provisioning(args, incoming, work_drive):
	"""Stage trusted offline inputs on the removable archive disk."""
	# Bound copying before mke2fs, including sparse files and an accidental
	# full binary cache. Preserve repository symlinks without following them.
	remaining = 256 << 20

	def copy_fixture(src, dst):
		nonlocal remaining
		source = Path(src)
		if not source.is_file():
			raise ValueError(f"fixture requires a regular file: {source}")
		remaining -= source.stat().st_size
		if remaining < 0:
			raise ValueError("Arise, repository, and binpkgs together must fit in 256 MiB")
		return shutil.copy2(src, dst)

	for source, name in ((args.repository, "gentoo"), (args.binpkgs, "binpkgs")):
		if not source.is_dir() or (incoming / name).resolve().is_relative_to(source.resolve()):
			raise ValueError(f"choose a separate {name} fixture directory outside the rehearsal")
		shutil.copytree(source, incoming / name, symlinks=True, copy_function=copy_fixture)
	lab = incoming / "awaken-lab"
	lab.mkdir()
	copy_fixture(args.arise, lab / "arise")
	(lab / "arise").chmod(0o755)
	(lab / "packages").write_text("".join(cp+"\n" for cp in args.package))
	write(lab / "install", """#!/bin/bash
export PATH=/usr/bin:/bin:/usr/sbin:/sbin HOME=/root USER=root LOGNAME=root LANG=C SHELL=/bin/bash
cd /awaken-lab || exit 1
mapfile -t packages < packages && (( ${#packages[@]} )) || exit 1
for cp in "${packages[@]}"; do
	./arise installed --has "$cp"
	case $? in
		0) echo "Already installed in the stage3: $cp"; exit 1 ;;
		1) ;;
		*) exit 1 ;;
	esac
done
db=(DB_OPTIONS)
opts=(--jobs 1 --usepkgonly --binpkg-respect-use)
./arise "${db[@]}" index &&
./arise "${db[@]}" "${opts[@]}" --pretend --save-plan /awaken-lab/plan.json install "${packages[@]}" &&
./arise "${db[@]}" "${opts[@]}" --approve-plan /awaken-lab/plan.json install "${packages[@]}"
""".replace("DB_OPTIONS", "--db /var/tmp/arise/index" if args.image else ""))
	write(lab / "verify", """#!/bin/sh
cd /awaken-lab || exit 1
[ -s packages ] || exit 1
while read -r cp; do
	echo "Checking installed package $cp"
	./arise installed --has "$cp" || { echo "Cannot confirm $cp is installed"; exit 1; }
	./arise installed --check "$cp" || exit 1
	grep -Fxq "$cp" /var/lib/portage/world || { echo "Missing world entry for $cp"; exit 1; }
done < packages
echo ARISE-PASS
""")
	setup = """cp -R /media/awaken-lab /mnt/ &&
	cp -R /media/gentoo /mnt/var/db/repos/ &&
	cp -R /media/binpkgs/. /mnt/var/cache/binpkgs/"""
	cleanup = "true"
	if args.image:
		# Keep the partial repository, local cache, and privileged test binary
		# out of the published filesystem. Use the disposable work volume.
		setup = """mkdir /mnt/awaken-lab /mnt/var/db/repos/gentoo &&
	mount -t tmpfs tmpfs /mnt/awaken-lab &&
	cp -R /media/awaken-lab/. /mnt/awaken-lab/ &&
	mount -o bind /media/gentoo /mnt/var/db/repos/gentoo &&
	mount -o bind /media/binpkgs /mnt/var/cache/binpkgs"""
		cleanup = """umount /mnt/var/cache/binpkgs &&
	umount /mnt/var/db/repos/gentoo &&
	umount /mnt/awaken-lab &&
	rmdir /mnt/awaken-lab /mnt/var/db/repos/gentoo"""
	return f"""! test -e /mnt/awaken-lab &&
	! test -e /mnt/var/db/repos/gentoo &&
	mkdir -p /mnt/var/db/repos /mnt/var/cache/binpkgs &&
	{setup} &&
	mkdir -p /mnt/var/tmp/arise &&
	mount -t ext4 {work_drive} /mnt/var/tmp/arise &&
	ln -s /proc/self/fd /dev/fd &&
	mount -o bind /dev /mnt/dev &&
	mount -t proc proc /mnt/proc &&
	mount -t sysfs sysfs /mnt/sys &&
	mount -t tmpfs tmpfs /mnt/run &&
	chroot /mnt /bin/bash /awaken-lab/install &&
	umount /mnt/run && umount /mnt/sys && umount /mnt/proc && umount /mnt/dev &&
	{cleanup} &&
	umount /mnt/var/tmp/arise &&
	echo PROVISION-PASS"""


# OpenRC can start local.d while dhcpcd is still acquiring a lease.
WAIT_FOR_IPV4 = """wait_for_ipv4() {
	tries=0
	while [ "$tries" -lt 30 ]; do
		ip -4 addr show scope global | grep 'inet ' && return 0
		sleep 1 || return 1
		tries=$((tries+1))
	done
	echo "No global IPv4 address after 30 seconds. Check VirtIO network support and DHCP."
	return 1
}
"""


# A minimal stage3 can have an active LV without a /dev/mapper alias.
# If findmnt cannot identify the filesystem, probe the actual mounted
# device by kernel number. Never second-guess a reported UUID mismatch.
CHECK_MOUNT = """check_mount() {
	actual=$(findmnt -nr -M "$1" -o UUID) || return 1
	if [ -z "$actual" ]; then
		number=$(findmnt -nr -M "$1" -o MAJ:MIN) || return 1
		node=$(readlink -f "/sys/dev/block/$number") || return 1
		device=/dev/${node##*/}
		echo "Checking $1 on $device ($number) directly"
		[ -b "$device" ] && [ "$(stat -c '%Hr:%Lr' "$device")" = "$number" ] || return 1
		actual=$(blkid -p -s UUID -o value "$device") || return 1
	fi
	[ "$actual" = "$2" ] && return 0
	echo "Expected $1 on UUID=$2, found ${actual:-no mounted filesystem with a readable UUID}"
	return 1
}"""


def stage3_guest(d, args, disks, tree, info, uid, boot_id, esp_id):
	# Pin a private copy so the bytes checked cannot change before decoding.
	if not args.stage3.is_file() or args.stage3.stat().st_size > 2 << 30:
		raise ValueError("use a regular stage3 file up to 2 GiB")
	copy = d / "stage3.tar.xz"
	shutil.copyfile(args.stage3, copy)
	incoming = d / "incoming"
	incoming.mkdir()
	digest = unpack_stage3(copy, args.sha512, incoming / "stage3.tar")
	drive = "/dev/vde" if len(disks) == 4 else "/dev/vdd"
	# Keep the serial job's free-space reserve off the small mapped root.
	# Both the read-only archive and writable scratch disk disappear on reboot.
	work_drive = "/dev/vdf" if len(disks) == 4 else "/dev/vde"
	provision = provisioning(args, incoming, work_drive) if args.package else "true"
	verify = "/awaken-lab/verify" if args.package else "true"
	disks.append(d / "archive.raw")
	run("mke2fs", "-q", "-t", "ext4", "-d", incoming, disks[-1], "2500M")
	if args.package:
		disks.append(d / "work.raw")
		run("mke2fs", "-q", "-t", "ext4", disks[-1], "2048M")
	fs = info["filesystem"]
	if args.image:
		key = f"/home/{args.user}/.ssh/authorized_keys"
		if args.nocloud:
			key = f"/var/lib/awaken-cloud/keys/{args.user}"
		checks = "true"
		if args.grow_root:
			checks = """[ "$(cat /sys/block/vda/vda3/size)" = 9437184 ] &&
	[ "$(( $(stat -f -c %b /) * $(stat -f -c %S /) ))" -gt 4294967296 ] && echo GROW-PASS"""
		verify = f"""[ "$(hostname)" = "{args.hostname}" ] &&
	id {args.user} &&
	[ "$(findmnt -nro FSROOT /)" = "/{info.get('subvolume', '')}" ] &&
	[ -s {key} ] &&
	{checks} &&
	rc-service sshd status &&
	rc-service dhcpcd status &&
	wait_for_ipv4 &&
	echo NETWORK-PASS &&
	{verify}"""
	(tree / "fstab").write_text(fstab(info, uid, boot_id, esp_id))
	write(tree / "verify.start", f"""#!/bin/sh
exec >/dev/console 2>&1
echo
echo "Checking Gentoo userspace in runlevel $RC_RUNLEVEL"
{CHECK_MOUNT}
{WAIT_FOR_IPV4 if args.image else ""}if check_mount / {uid} && check_mount /boot {boot_id} && check_mount /boot/efi {esp_id} &&
	[ -s /boot/awaken-*/linux ] && [ -s /boot/efi/EFI/BOOT/BOOTX64.EFI ] &&
	echo MOUNTS-PASS &&
	{verify} &&
	[ "$RC_RUNLEVEL" = default ] && [ /proc/1/exe -ef /sbin/init ] &&
	[ -s /etc/gentoo-release ] && [ -s /var/db/pkg/sys-apps/openrc-[0-9]*/CONTENTS ] &&
	grep -q ' / {fs} rw,' /proc/mounts && echo probe > /probe && [ "$(cat /probe)" = probe ]; then
	cat /etc/gentoo-release
	echo OPENRC-PASS
fi
sync
/sbin/reboot -f
""")
	review = "awaken guide --profile /machine.json" if getattr(args, "machine", None) else "awaken plan"
	finish = "true" if args.image else "cp /fstab /mnt/etc/fstab && cp /verify.start /mnt/etc/local.d/awaken.start"
	return f"""mkdir /media &&
	mount -t ext4 -o ro {drive} /media &&
	{{ [ ! -d /mnt/lost+found ] || rmdir /mnt/lost+found; }} &&
	echo STAGE3-CHECK &&
	{review} --target /mnt --stage3 /media/stage3.tar --sha512 {digest} --json &&
	echo STAGE3-EXTRACT &&
	tar -xf /media/stage3.tar --numeric-owner -C /mnt &&
	{provision} &&
	umount /media &&
	test -x /mnt/sbin/init && test -f /mnt/etc/init.d/local &&
	{finish} &&
	echo STAGE3-PASS"""


def login_key(path):
	# Never put a private key or options in the installer initramfs.
	if not path.is_file():
		raise ValueError("supply a regular SSH public key file")
	with path.open("rb") as f:
		data = f.read(4097)
	lines = data.splitlines()
	if len(data) <= 4096 and len(lines) == 1:
		fields = lines[0].split()
		if len(fields) >= 2 and fields[0] == b"ssh-ed25519":
			raw = base64.b64decode(fields[1], validate=True)
			if len(raw) == 51 and raw.startswith(b"\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"):
				return b"ssh-ed25519 " + fields[1] + b"\n"
	raise ValueError("supply one plain Ed25519 public key")


def image_profile(args, info):
	"""Use the same validated choices on the host and in the installer."""
	if not args.image or args.user is not None or args.hostname is not None or args.nocloud:
		raise ValueError("--profile requires --image and supplies --user, --hostname, and --nocloud")
	try:
		report = run(args.awaken, "guide", "--profile", args.profile, "--json", stdout=subprocess.PIPE)
	except subprocess.CalledProcessError as error:
		raise ValueError("awaken guide could not review the machine profile") from error
	machine = json.loads(report.stdout)["machine"]
	if machine.get("init", "openrc") != "openrc":
		raise ValueError("this export harness requires OpenRC. Use awaken provision for systemd images")
	if machine["login"] not in ("ssh", "nocloud") or machine["network"] != "dhcp":
		raise ValueError("image profiles require DHCP and ssh or nocloud login")
	if machine["storage"] != "plain" or machine["loader"] != "grub-efi":
		raise ValueError("image profiles require plain storage and GRUB UEFI")
	if (machine["filesystem"] != info["filesystem"] or machine.get("subvolume", "") != info.get("subvolume", "")
			or machine["kernel"] != info["mode"] or machine["initramfs"] != info["initramfs"]):
		raise ValueError("the machine profile and boot bundle disagree on the root or kernel")
	args.user, args.hostname = machine["user"], machine["hostname"]
	args.nocloud = machine["login"] == "nocloud"
	if args.nocloud:
		# The real hostname belongs only on the detachable seed.
		machine["hostname"] = "awaken-template"
	args.machine = machine


def image_settings(args, info):
	if not args.stage3 or not args.user or not args.hostname or not args.authorized_key:
		raise ValueError("--image needs --stage3, --hostname, --user, and --authorized-key")
	if (info.get("filesystem") not in ("ext4", "xfs", "btrfs") or info.get("encrypted") or info.get("logical_volume")
			or not info.get("root_device", "").startswith("UUID=")):
		raise ValueError("image export needs a plain ext4, XFS, or Btrfs bundle with a filesystem UUID")
	if not re.fullmatch(r"[a-z_][a-z0-9_-]{0,30}", args.user) or args.user == "root":
		raise ValueError("choose a new non-root login")
	if not re.fullmatch(r"[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?", args.hostname) or args.hostname == "localhost":
		raise ValueError("choose a lowercase hostname")
	args.login_key = login_key(args.authorized_key)
	if os.path.lexists(args.image) or not args.image.parent.is_dir():
		raise ValueError("choose a new image directory under an existing directory")


def image_install(args, tree, disks, boot_id, esp_id):
	# The tar disk follows the archive and optional package workspace.
	if len(disks) != (5 if args.package else 4):
		raise ValueError("unexpected image disk layout")
	output = "/dev/vdf" if args.package else "/dev/vde"
	disks.append(tree.parent / "stage4.tar")
	with disks[-1].open("xb") as dst:
		dst.truncate(3 << 30)
	cmd = "awaken install --target /mnt --from /bundle"
	if getattr(args, "machine", None):
		(tree / "machine.json").write_text(json.dumps(args.machine))
		cmd += " --profile /machine.json"
	else:
		cmd += f" --user {args.user} --network dhcp"
		cmd += " --hostname awaken-template --nocloud" if args.nocloud else f" --hostname {args.hostname}"
	if args.grow_root:
		cmd += " --grow-root"
	if not args.nocloud:
		(tree / "login.pub").write_bytes(args.login_key)
		cmd += " --authorized-key /login.pub"
	if args.allow_root_key:
		cmd += " --allow-root-key"
	return f"""test ! -e /dev/disk/by-uuid &&
	{cmd} &&
	{cmd} --apply &&
	grep -q '^UUID={boot_id} /boot ext4 ' /mnt/etc/fstab &&
	grep -q '^UUID={esp_id} /boot/efi vfat ' /mnt/etc/fstab &&
	test ! -e /mnt/etc/local.d/awaken.start &&
	test ! -e /mnt/etc/machine-id &&
	chroot /mnt /usr/bin/tar --numeric-owner --acls --xattrs -cpf - . > {output} &&
	echo STAGE4-PASS"""


def assemble(image, parts):
	"""Build a new GPT file without loop devices, host mounts, or root."""
	mib = 1 << 20
	sizes = [p.stat().st_size for p in parts]
	if len(parts) != 3 or any(size % mib or not size for size in sizes):
		raise ValueError("expected three MiB-aligned partitions")
	with image.open("xb") as out:
		out.truncate(sum(sizes) + 2*mib)
	layout = "label: gpt\nunit: sectors\n"
	offset = mib
	for kind, size in zip(("U", "L", "L"), sizes):
		layout += f"start={offset//512},size={size//512},type={kind}\n"
		offset += size
	run("sfdisk", "--quiet", "--no-reread", "--no-tell-kernel", image, input=layout, text=True)
	with image.open("r+b") as out:
		out.seek(mib)
		for part in parts:
			with part.open("rb") as src:
				shutil.copyfileobj(src, out, mib)
	run("sfdisk", "--verify", image)


def trim_tar(path, args=None):
	required = {}
	if args:
		required = {
			"etc/hostname": (args.hostname+"\n").encode(),
			f"home/{args.user}/.ssh/authorized_keys": args.login_key,
			"boot/efi/EFI/BOOT/BOOTX64.EFI": None,
			"etc/fstab": None,
		}
		if args.nocloud:
			del required[f"home/{args.user}/.ssh/authorized_keys"]
			required.update({"etc/hostname": b"awaken-template\n", "etc/awaken-cloud.json": None,
				"etc/init.d/awaken-cloud": None, "usr/local/libexec/awaken": None})
		elif args.allow_root_key:
			required["root/.ssh/authorized_keys"] = args.login_key

	# The guest wrote to a fixed-size zeroed disk. Follow tar headers so that
	# trailing zeros inside the last member remain part of that file.
	with tarfile.open(path, mode="r:") as archive:
		for member in archive:
			if not args:
				continue
			name = member.name.removeprefix("./")
			if (name in ("etc/machine-id", "etc/local.d/awaken.start", "awaken-lab")
					or name.startswith(("etc/ssh/ssh_host_", "awaken-lab/"))
					or args.nocloud and name.startswith("var/lib/awaken-cloud/") and not member.isdir()
					or name.endswith("/authorized_keys") and name not in required):
				raise ValueError(f"unexpected identity or test file in stage4: {name!r}")
			if name in required:
				expected = required.pop(name)
				if not member.isfile() or not member.size:
					raise ValueError(f"invalid stage4 file: {name!r}")
				if expected is not None and (member.size != len(expected) or archive.extractfile(member).read() != expected):
					raise ValueError(f"stage4 login settings do not match: {name!r}")
		if required:
			raise ValueError(f"missing required stage4 files: {sorted(required)}")
		end = archive.offset
	with path.open("r+b") as raw:
		raw.seek(end)
		if not end or raw.read(1024) != bytes(1024):
			raise ValueError("incomplete stage4 export")
		raw.truncate(end + 1024)


def probe_script(info, packages):
	# storage() already validated the mount arguments. Run on the trial only.
	fs = info["filesystem"]
	opts = "-o subvol="+info["subvolume"] if info.get("subvolume") else ""
	extra = "true"
	if packages:
		extra = """mkdir /media &&
	mount -t ext4 -o ro /dev/vdb /media &&
	mkdir /mnt/awaken-lab &&
	cp /media/awaken-lab/arise /media/awaken-lab/packages /media/awaken-lab/verify /mnt/awaken-lab/ &&
	umount /media"""
	return f"""#!/bin/busybox sh
export PATH=/bin
/bin/busybox mount -t devtmpfs devtmpfs /dev &&
	/bin/busybox mount -t proc proc /proc &&
	/bin/busybox --install -s /bin &&
	mount -t {fs} {opts} /dev/vda3 /mnt &&
	cp /verify.start /mnt/etc/local.d/awaken.start &&
	{extra} &&
	sync && umount /mnt && echo PROBE-PASS
/bin/busybox reboot -f
"""


def convert_disk(image):
	target = image.with_suffix(".qcow2")
	run("qemu-img", "convert", "-f", "raw", "-O", "qcow2", "-o", "compat=1.1", image, target)
	run("qemu-img", "check", "-f", "qcow2", target)
	run("qemu-img", "compare", "-f", "raw", "-F", "qcow2", image, target)
	return target


def export_image(args, d, disks, installer):
	root, boot, esp, *_, stage = disks
	trim_tar(stage, args)
	image = d / "gentoo.raw"
	assemble(image, [esp, boot, root])
	# Never mount or boot the published image writable.
	if args.qcow2:
		target = convert_disk(image)
		trial = d / "trial.qcow2"
		run("qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", target, trial)
	else:
		trial = d / "trial.raw"
		shutil.copyfile(image, trial)
	vm(args, [trial] + ([d / "archive.raw"] if args.package else []), installer, [b"PROBE-PASS"])
	verify_and_publish(args, d, image, stage, trial)


def verify_and_publish(args, d, image, stage, trial):
	# Boot from disk. No optional PXE ROM or access to the external network.
	checks = [b"MOUNTS-PASS", b"NETWORK-PASS", b"OPENRC-PASS"]
	if args.package:
		checks.append(b"ARISE-PASS")
	options = ["-bios", args.firmware, "-boot", "order=c,strict=on",
		"-netdev", "user,id=nic,restrict=on", "-device", "virtio-net-pci,netdev=nic,romfile="]
	artifacts = [image, stage]
	if args.qcow2:
		artifacts.append(image.with_suffix(".qcow2"))
	if args.nocloud:
		seed = d / "seed.img"
		artifacts.append(seed)
		# Assign PCI addresses in boot order so the seed is always vdb.
		options += ["-drive", f"file={seed},if=none,id=seed,readonly=on,format=raw",
			"-device", "virtio-blk-pci,drive=seed,addr=0x10"]
		if args.grow_root:
			if args.qcow2:
				run("qemu-img", "resize", "-f", "qcow2", trial, "+512M")
			else:
				with trial.open("r+b") as f:
					f.truncate(trial.stat().st_size + (512 << 20))
			checks.append(b"GROW-PASS")
	vm(args, [trial], options, checks)
	result = d / "result"
	result.mkdir(mode=0o700)
	with (result / "SHA512SUMS").open("x") as sums:
		for artifact in artifacts:
			artifact.chmod(0o600)
			with artifact.open("rb") as src:
				print(hashlib.file_digest(src, "sha512").hexdigest(), " "+artifact.name, file=sums)
			artifact.rename(result / artifact.name)
	# Publish only a complete, tested set on the destination filesystem.
	libc = ctypes.CDLL(None, use_errno=True)
	if libc.renameat2(-100, os.fsencode(result), -100, os.fsencode(args.image), 1):
		raise OSError(ctypes.get_errno(), "cannot publish new image directory")
	print("Created", ", ".join(p.name for p in artifacts), "and SHA512SUMS in", args.image)


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	for name in ("bundle", "awaken", "busybox", "firmware"):
		parser.add_argument("--" + name, type=lambda s: Path(s).resolve(strict=True), required=True)
	for name in ("lvm", "cryptsetup"):
		parser.add_argument("--" + name, type=lambda s: Path(s).resolve(strict=True), help="static fixture tool for the installer guest")
	parser.add_argument("--stage3", type=Path, help="trusted amd64 OpenRC stage3.tar.xz for a full userspace boot")
	parser.add_argument("--sha512", help="verified SHA-512 for the compressed stage3")
	parser.add_argument("--arise", type=Path, help="trusted static Arise for offline package installation")
	parser.add_argument("--repository", type=Path, help="small trusted Gentoo repository with the target profile")
	parser.add_argument("--binpkgs", type=Path, help="trusted local binary package cache for the target")
	parser.add_argument("--package", action="append", type=package_name, help="new category/package to install and check after boot")
	parser.add_argument("--qcow2", action="store_true", help="also export and boot-test a standalone QCOW2 disk")
	parser.add_argument("--btrfs", type=lambda s: Path(s).resolve(strict=True),
		help="trusted static btrfs for subvolume creation and, with --grow-root, first-boot growth")
	parser.add_argument("--xfs-growfs", type=lambda s: Path(s).resolve(strict=True),
		help="trusted static xfs_growfs to include for first-boot growth")
	parser.add_argument("--image", type=Path, help="export a new GPT image and pre-boot stage4 directory")
	parser.add_argument("--profile", type=Path, help="machine profile from awaken guide for SSH or NoCloud images")
	parser.add_argument("--user", help="new wheel account for the image")
	parser.add_argument("--hostname", help="lowercase hostname for the image")
	parser.add_argument("--authorized-key", type=Path, help="one Ed25519 public key for SSH with DHCP")
	parser.add_argument("--allow-root-key", action="store_true", help="also authorize this key for root SSH in the image")
	parser.add_argument("--nocloud", action="store_true", help="keep the login key and hostname on a separate seed.img")
	parser.add_argument("--grow-root", action="store_true", help="expand the NoCloud GPT root at first boot")
	parser.add_argument("--kvm", action="store_true", help="use hardware virtualization for trusted inputs")
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--rom-dir")
	parser.add_argument("--bios")
	args = parser.parse_args()
	if args.qcow2 and (not args.image or not shutil.which("qemu-img")):
		parser.error("--qcow2 requires --image and qemu-img")
	if args.nocloud and not args.image:
		parser.error("--nocloud requires --image")
	if (args.stage3 is None) != (args.sha512 is None):
		parser.error("use --stage3 and --sha512 together")
	inputs = (args.arise, args.repository, args.binpkgs, args.package)
	if any(inputs) and not (args.stage3 and all(inputs)):
		parser.error("use --arise, --repository, --binpkgs and --package together with --stage3")
	info = json.loads((args.bundle / "awaken.json").read_text())
	try:
		if args.profile:
			image_profile(args, info)
		if args.grow_root and not args.nocloud:
			parser.error("--grow-root requires --nocloud")
		if args.image:
			image_settings(args, info)
		elif any((args.user, args.hostname, args.authorized_key, args.allow_root_key)):
			parser.error("login settings require --image")
		fs_uuid, setup = storage(info, bool(args.stage3))
	except (ValueError, KeyError, TypeError, AttributeError, OSError) as error:
		parser.error(str(error))
	required = []
	if info.get("encrypted"):
		required.append("cryptsetup")
	if info.get("logical_volume"):
		required.append("lvm")
	if info.get("subvolume"):
		required.append("btrfs")
	helper = None
	if args.grow_root:
		helper = {"xfs": "xfs_growfs", "btrfs": "btrfs"}.get(info["filesystem"])
		if helper and not getattr(args, helper):
			helper = None  # Require an installed tool in the stage3 instead.
		if helper and helper not in required:
			required.append(helper)
	if args.xfs_growfs and helper != "xfs_growfs":
		parser.error("--xfs-growfs requires --grow-root and an XFS bundle")
	for tool in required:
		if not getattr(args, tool):
			parser.error(f"supply a static --{tool} to prepare this guest")
	fs = info["filesystem"]
	mapped = info.get("logical_volume") or info.get("encrypted")
	with tempfile.TemporaryDirectory(prefix="awaken-rehearsal-", dir=args.image.absolute().parent if args.image else None) as tmp:
		d = Path(tmp)
		if "," in tmp or "\n" in tmp:
			parser.error("choose a TMPDIR without commas")
		if args.nocloud:
			pub = d / "trial.pub"
			pub.write_bytes(args.login_key)
			run(args.awaken, "cloud", "seed", "--hostname", args.hostname, "--instance-id", str(uuid.uuid4()),
				"--authorized-key", pub, "--output", d / "seed.img", "--apply")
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
		if args.image:
			sizes = (4096, 192, 192)
		for image, size in zip(disks, sizes):
			with image.open("xb") as f:
				f.truncate(size << 20)
		seed = disks[-1] if mapped else root
		boot_id = str(uuid.uuid4())
		serial = uuid.uuid4().hex[:8].upper()
		esp_id = serial[:4] + "-" + serial[4:]
		if args.stage3:
			fs_uuid = fs_uuid or str(uuid.uuid4())
			try:
				populate = stage3_guest(d, args, disks, tree, info, fs_uuid, boot_id, esp_id)
			except (lzma.LZMAError, EOFError) as error:
				parser.error(f"invalid or truncated stage3 XZ archive ({error})")
			except (ValueError, OSError) as error:
				parser.error(str(error))
		else:
			populate = minimal_guest(tree, fs)
		run(*format_root(fs, fs_uuid, seed))
		for name in required:
			shutil.copyfile(getattr(args, name), tree / "bin" / name)
			(tree / "bin" / name).chmod(0o755)
		run("mke2fs", "-q", "-t", "ext4", "-U", boot_id, boot)
		run("mkfs.fat", "-F", "32", "-i", serial, esp)
		shutil.copytree(args.bundle, tree / "bundle")
		checks = [b"UNMOUNTED-REJECT-PASS"]
		if mapped:
			setup += " &&\n\t" + check_mapped_root(tree, info)
			checks.extend([b"DISK-REJECT-PASS", b"GUIDE-STACK-PASS"])
		if args.package:
			checks.append(b"PROVISION-PASS")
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
		install_boot = """awaken kernel install --from /bundle --target /mnt --json &&
	awaken kernel install --from /bundle --target /mnt --apply &&
	! awaken kernel install --from /bundle --target /mnt --apply"""
		if args.image:
			install_boot = image_install(args, tree, disks, boot_id, esp_id)
			if helper:
				version = "-V" if helper == "xfs_growfs" else "version"
				install_boot = f"""/bin/{helper} {version} &&
	mkdir -p /mnt/usr/local/libexec &&
	mkdir /mnt/usr/local/libexec/awaken-growth &&
	cp /bin/{helper} /mnt/usr/local/libexec/awaken-growth/ &&
	{install_boot}"""
			write(tree / "probe", probe_script(info, args.package))
			checks.append(b"STAGE4-PASS")
		checks.append(b"INSTALL-PASS")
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
	test ! -e /dev/disk/by-uuid &&
	! awaken guide --disk /dev/vdb --hostname guest --user tester --json --save /run/refused.json >/run/review &&
	grep -q '"blocked":true' /run/review &&
	grep -Fq '"formats":["ext"]' /run/review &&
	test ! -e /run/refused.json &&
	echo UNMOUNTED-REJECT-PASS &&
	STORAGE_SETUP &&
	POPULATE_ROOT &&
	$bb mount /dev/vdb /mnt/boot &&
	$bb mkdir /mnt/boot/efi &&
	$bb mount -t vfat /dev/vdc /mnt/boot/efi &&
	check_mismatch /wrong.json STACK-REJECT-PASS &&
	check_mismatch /top.json SUBVOL-REJECT-PASS &&
	INSTALL_BOOT &&
	$bb sync && $bb umount /mnt/boot/efi && $bb umount /mnt/boot && $bb umount /mnt
}
if install_guest; then echo INSTALL-PASS; fi
$bb reboot -f
""".replace("POPULATE_ROOT", populate).replace("INSTALL_BOOT", install_boot).replace("STORAGE_SETUP", setup))
		archive = d / "installer.cpio"
		names = [str(p.relative_to(tree)) for p in sorted(tree.rglob("*"))]
		with archive.open("xb") as f:
			run("cpio", "-o", "-H", "newc", "--null", "--owner=0:0", cwd=tree,
				input=("\0".join(names)+"\0").encode(), stdout=f)
		print(f"Preparing {fs} on disposable guest disks...", flush=True)
		def installer(entry):
			return (["-bios", args.bios] if args.bios else []) + [
				"-kernel", args.bundle / info["boot"] / "linux", "-initrd", archive,
				"-append", f"console=ttyS0,115200 loglevel=4 rdinit=/{entry} reboot=k panic=1"]
		vm(args, disks, installer("init"), checks)
		if args.image:
			return export_image(args, d, disks, installer("probe"))
		# Keep /dev/vda stable and let Linux see both boot disks even without ATA.
		boot_checks = [b"ROOT-PASS"]
		if args.stage3:
			boot_checks = [b"MOUNTS-PASS"]
			if args.package:
				boot_checks.append(b"ARISE-PASS")
			boot_checks.append(b"OPENRC-PASS")
		print("Booting through UEFI without the installer...", flush=True)
		vm(args, [root, boot, esp],
			["-bios", args.firmware, "-boot", "order=c,strict=on"],
			boot_checks, unlock=info.get("encrypted", False))


if __name__ == "__main__":
	main()
