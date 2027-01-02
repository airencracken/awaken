#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Add the Awaken toolkit to a signed Gentoo amd64 LiveGUI image."""
import argparse
import datetime
import hashlib
import os
from pathlib import Path
import re
import shutil
import stat
import struct
import subprocess
import sys
import tempfile
import uuid

# Primary fingerprints, including signatures made by their signing subkeys.
WEEKLY = "13EBBDBEDE7A12775DFDB1BABB572E0E2D182910"
REPOSITORY = "DCD05B71EAB94199527F44ACDB6B8C1F96D8BF6D"
TOOLS = ("awaken", "arise", "maize")
# openai/codex rust-v0.180.0, codex-package-x86_64-unknown-linux-musl.tar.zst
CODEX_SHA256 = "dcc97abc0a36f577c9705f9906e3fdfb041561389dacf1e1ed18e3f09f0128a1"
# Explicit, pinned Linux x86_64 executables. Only the named file is copied.
AGENTS = {
	"claude": ("Claude Code", "2.1.358", "b4867406bbf4053e627d466a46dde08b509962e4f0cd240deefc08ed440617d5"),
	"opencode": ("OpenCode", "2.7.0", "bf3ddd8cf109662af4653847461b6e557dc3cf5b1595af72bfea8dbc837f9f6a"),
	"grok": ("Grok Build", "2.0.31", "096dcc26c625c745dc045761b5ca3025c2c95b954f049af1de4b4af6ec6287fc"),
	"agy": ("Google Antigravity CLI", "1.6.7", "aecc6f5f38c7b8176a3b8ce4e5bf43f400a07a23d81cd892cb24cfcf73ab2eb6"),
}
WRAPPER = """#!/bin/sh
cli=/run/initramfs/live/awaken/{path}
if [ ! -x "$cli" ]; then
	echo '{title} requires the normal live boot with the USB drive attached.' >&2
	exit 1
fi
exec "$cli" "$@"
"""
AGENT_LAUNCHER = """[Desktop Entry]
Type=Application
Name={title}
Comment=Start a new {title} session in the live desktop
Exec=/usr/local/bin/{name}
Terminal=true
Icon=utilities-terminal
Categories=Development;
"""
CODEX_GUIDE = """
Optional Codex CLI

Connect to the internet first. Open Konsole as the live desktop user and
run codex login, then codex. Use codex logout before leaving the session.
Keep the USB attached. This is a new session without prior conversations.
To start, ask Codex to read /opt/awaken/README.txt, identify the wireless
adapter, and check connectivity without writing to the internal disk.
"""
LAUNCHER = """[Desktop Entry]
Type=Application
Name=Awaken installation guide
Comment=Plan a Gentoo installation without writing to disk
Exec=/usr/local/bin/awaken guide --tui
Terminal=true
Icon=system-software-install
Categories=System;
"""
GUIDE = """Awaken Live  |  Local Gentoo installation kit

Start in a terminal. These commands inspect the live machine and plan only.

  awaken disks --tui
  maize watch --once
  awaken guide --tui

For Wi-Fi, use the live desktop network menu or run nmtui. To check the
radio, hardware driver, connection, and DNS before partitioning, run

  rfkill list
  lspci -nnk | grep -A3 -i 'network controller'
  nmcli -f DEVICE,TYPE,STATE device
  getent hosts distfiles.gentoo.org

Recheck after disconnecting and reconnecting. A live connection does not
configure wireless on the installed system. Keep passphrases out of reports.

Inspect a mounted installation as root before rebooting.

  awaken resume --target /mnt/gentoo
  awaken doctor --target /mnt/gentoo --running
  ROOT=/mnt/gentoo arise doctor network

Confirm the disk model and backups separately. The guide does not partition
or format a physical disk. Check Secure Boot before using unsigned GRUB.
Save reports outside the live system if you need them after reboot.

Offline archives stay on the boot medium in /run/initramfs/live/awaken.
Verify the original kit with the following command in a normal live boot.

  cd /run/initramfs/live/awaken && sha256sum -c SHA256SUMS
"""


def digest(path):
	with path.open("rb") as f:
		return hashlib.file_digest(f, "sha256").hexdigest()


def copy_file(src, dst, mode=0o644):
	if not stat.S_ISREG(src.lstat().st_mode):
		raise ValueError(f"expected regular file: {src}")
	dst.parent.mkdir(parents=True, exist_ok=True)
	with src.open("rb") as f, dst.open("xb") as out:
		shutil.copyfileobj(f, out, 1024*1024)
	dst.chmod(mode)


def authenticate(source, directory, keyring, signer):
	# Work from a private copy so a later change to the download cannot
	# substitute different bytes between signature verification and use.
	data = directory / source.name
	suffix = ".gpgsig" if signer == REPOSITORY else ".asc"
	signature = directory / (source.name+suffix)
	copy_file(source, data)
	copy_file(source.with_name(signature.name), signature)
	status = subprocess.check_output(["gpgv", "--keyring", keyring, "--status-fd", "1",
		signature, data], text=True)
	valid = [line.split() for line in status.splitlines() if line.startswith("[GNUPG:] VALIDSIG ")]
	if len(valid) != 1 or len(valid[0]) != 12 or valid[0][-1] != signer:
		raise ValueError(f"unexpected signer for {source.name}")
	return data, int(valid[0][4])


def binary(src, dest):
	copy_file(src, dest, 0o755)
	with dest.open("rb") as f:
		header = f.read(64)
		if (len(header) != 64 or header[:6] != b"\x7fELF\x02\x01" or header[18:20] != b"\x3e\x00"
				or header[16:18] not in (b"\x02\x00", b"\x03\x00")):
			raise ValueError(f"expected amd64 Linux ELF executable: {src}")
		offset, = struct.unpack_from("<Q", header, 32)
		size, count = struct.unpack_from("<HH", header, 54)
		if size != 56 or count == 0 or offset+size*count > dest.stat().st_size:
			raise ValueError(f"invalid program headers: {src}")
		f.seek(offset)
		types = {int.from_bytes(f.read(size)[:4], "little") for _ in range(count)}
		if 1 not in types or 3 in types:  # PT_LOAD, PT_INTERP
			raise ValueError(f"expected a standalone binary without an ELF interpreter: {src}")


def add_codex(source, root):
	# Never import a user's installation directory, configuration, or tokens.
	# Verify a private copy before extracting the pinned distribution.
	with tempfile.TemporaryDirectory(dir=root.parent) as tmp:
		archive = Path(tmp)/"codex.tar.zst"
		copy_file(source, archive)
		if digest(archive) != CODEX_SHA256:
			raise ValueError("expected the official Codex 0.180.0 Linux x86_64 musl package (.tar.zst)")
		pkg = root/"awaken/codex"
		pkg.mkdir()
		subprocess.run(["tar", "--no-same-owner", "--no-same-permissions", "-xf", archive, "-C", pkg],
			check=True, env={k: v for k, v in os.environ.items() if k != "TAR_OPTIONS"})
	launcher(root, "codex", "Codex CLI", "codex/bin/codex")


def launcher(root, name, title, path):
	wrapper = root/"updates/usr/local/bin"/name
	wrapper.write_text(WRAPPER.format(title=title, path=path))
	wrapper.chmod(0o755)
	desktop = root/"updates/usr/share/applications"/(name+".desktop")
	desktop.write_text(AGENT_LAUNCHER.format(title=title, name=name))


def add_agents(args, root):
	lines = []
	for name, (title, version, checksum) in AGENTS.items():
		source = getattr(args, name)
		if not source:
			continue
		path = "bin/"+name
		dest = root/"awaken"/path
		copy_file(source, dest)
		if digest(dest) != checksum:
			raise ValueError(f"expected the official {title} {version} Linux x86_64 executable")
		dest.chmod(0o755)
		launcher(root, name, title, path)
		lines.append(f"  {name}  ({title} {version})")
	if not lines:
		return ""
	return """
Optional terminal assistants

Keep the USB attached. Connect to the internet, then run a command
as the live desktop user. Review what you share and sign out before
leaving the session. Never share disk passphrases or recovery keys.

""" + "\n".join(lines) + "\n"


def payload(args, root, keyring, base):
	kit = root/"awaken"
	kit.mkdir(parents=True)
	for name in TOOLS:
		binary(args.tools/name, root/"updates/usr/local/bin"/name)
	if args.helpers:
		for name in ("busybox", "cryptsetup", "lvm"):
			binary(args.helpers/name, root/"updates/opt/awaken/helpers"/name)
	for archive, pattern, signer in (
			(args.stage3, r"stage3-amd64-(?:openrc|systemd)-[0-9]{8}T[0-9]{6}Z\.tar\.xz", WEEKLY),
			(args.snapshot, r"gentoo-[0-9]{8}\.tar\.xz", REPOSITORY)):
		if archive:
			if not re.fullmatch(pattern, archive.name):
				raise ValueError(f"unexpected archive name: {archive.name}")
			authenticate(archive, kit, keyring, signer)
	for pkg in args.binpkg:
		parts = pkg.parts[-3:]
		if (len(parts) != 3 or not pkg.name.endswith(".gpkg.tar")
				or any(not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9+_.-]*", part) for part in parts)):
			raise ValueError("expected category/package/name.gpkg.tar")
		copy_file(pkg, (kit/"binpkgs").joinpath(*parts))
	desktop = root/"updates/usr/share/applications/awaken-guide.desktop"
	desktop.parent.mkdir(parents=True)
	desktop.write_text(LAUNCHER)
	guide = GUIDE + add_agents(args, root)
	if args.codex_package:
		add_codex(args.codex_package, root)
		guide += CODEX_GUIDE
	(kit/"README.txt").write_text(guide)
	(root/"updates/opt/awaken").mkdir(exist_ok=True, parents=True)
	(root/"updates/opt/awaken/README.txt").write_text(guide)
	(kit/"BASE.txt").write_text(f"{digest(base)}  {base.name}\n")
	manifest = []
	for item in sorted(root.rglob("*")):
		if item.is_dir():
			item.chmod(0o755)
		else:
			manifest.append(f"{digest(item)}  {os.path.relpath(item, kit)}\n")
	(kit/"SHA256SUMS").write_text("".join(manifest))


def xorriso(*args):
	return subprocess.check_output(["xorriso", "-no_rc", "-abort_on", "FAILURE",
		"-return_with", "FAILURE", "32", *args], text=True)


def boot_report(image):
	report = xorriso("-indev", image, "-report_el_torito", "plain", "-report_system_area", "plain")
	platforms = re.findall(r"El Torito boot img\s*:\s*\d+\s+(\w+)\s+y\b", report)
	if (not {"BIOS", "UEFI"}.issubset(platforms) or "grub2-mbr" not in report
			or not re.search(r"GPT partition path\s*:\s*\d+\s+/efi\.img\b", report)):
		raise ValueError("expected hybrid BIOS and UEFI boot support")
	# sfdisk can exit successfully even when the backup GPT is misplaced.
	verify = subprocess.check_output(["sfdisk", "--verify", image], stderr=subprocess.STDOUT,
		text=True, env=dict(os.environ, LC_ALL="C"))
	if "No errors detected." not in verify.splitlines():
		raise ValueError(f"partition verification failed: {verify}")
	return platforms


def assemble(args, tmp):
	keyring = tmp/"release.gpg"
	subprocess.run(["gpg", "--batch", "--no-options", "--homedir", tmp, "--dearmor",
		"-o", keyring, args.keys.absolute()], check=True)
	if not re.fullmatch(r"livegui-amd64-\d{8}T\d{6}Z\.iso", args.iso.name):
		raise ValueError("expected the original dated Gentoo amd64 LiveGUI ISO filename")
	base, epoch = authenticate(args.iso, tmp, keyring, WEEKLY)
	boot = boot_report(base)
	root = tmp/"tree"
	payload(args, root, keyring, base)
	# Dracut's apply-live-updates hook copies only /updates into the live
	# overlay. Leave bulky offline archives on the read-only boot medium.
	out = tmp/"augmented.iso"
	stamp = datetime.datetime.fromtimestamp(epoch, datetime.timezone.utc).strftime("%Y%m%d%H%M%S00")
	# Replaying HFS+ can overlap the EFI partition. Target PC firmware only.
	# Keep padding inside the image so the backup GPT remains at its end.
	guid = uuid.uuid5(uuid.NAMESPACE_URL, "urn:sha256:"+digest(root/"awaken/SHA256SUMS"))
	xorriso("-indev", base, "-outdev", out, "-compliance", "iso_9660_level=3:no_emul_toc", "-padding", "included",
		"-map", root/"updates", "/updates", "-map", root/"awaken", "/awaken",
		"-chown_r", "0", "/updates", "/awaken", "--", "-chgrp_r", "0", "/updates", "/awaken", "--",
		"-boot_image", "any", "replay", "-hfsplus", "off", "-boot_image", "any", f"gpt_disk_guid={guid}",
		"-volume_date", "uuid", stamp, "-volume_date", "all_file_dates", stamp,
		"-commit", "-end")
	if boot_report(out) != boot:
		raise ValueError("boot catalog changed")
	probe = tmp/"readback"
	probe.mkdir()
	xorriso("-osirrox", "on", "-indev", out, "-extract", "/updates", probe/"updates",
		"-extract", "/awaken", probe/"awaken")
	for item in root.rglob("*"):
		if item.is_file():
			copy = probe/item.relative_to(root)
			if digest(item) != digest(copy) or (item.stat().st_mode ^ copy.stat().st_mode) & 0o111:
				raise ValueError(f"toolkit readback mismatch for {item.name}")
	return out


def build(args):
	out = args.output.absolute()
	if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._+-]*\.iso", out.name):
		raise ValueError("choose a simple output filename ending in .iso")
	checksum = out.with_name(out.name+".sha256")
	if os.path.lexists(out) or os.path.lexists(checksum):
		raise FileExistsError("choose a new ISO and checksum path")
	with tempfile.TemporaryDirectory(prefix=".awaken-live-", dir=out.parent) as scratch:
		tmp = Path(scratch)
		image = assemble(args, tmp)
		sums = tmp/"SHA256SUMS"
		sums.write_text(f"{digest(image)}  {out.name}\n")
		os.link(image, out)
		try:
			os.link(sums, checksum)
		except OSError:
			if out.samefile(image):
				out.unlink()
			raise
	print("Created", out, "and", checksum)


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	parser.add_argument("--iso", type=Path, required=True, help="original dated LiveGUI ISO with adjacent .asc")
	parser.add_argument("--keys", type=Path, default=Path("/usr/share/openpgp-keys/gentoo-release.asc"))
	parser.add_argument("--tools", type=Path, required=True, help="trusted static awaken, maize and arise binaries")
	parser.add_argument("--helpers", type=Path, help="directory with static busybox, cryptsetup and lvm")
	parser.add_argument("--codex-package", type=Path, help="optional pinned Codex CLI 0.180.0 Linux musl .tar.zst")
	for name, (title, version, _) in AGENTS.items():
		parser.add_argument("--"+name, type=Path, help=f"optional pinned {title} {version} Linux amd64 executable")
	parser.add_argument("--stage3", type=Path, help="dated amd64 tar.xz with adjacent .asc")
	parser.add_argument("--snapshot", type=Path, help="dated gentoo-YYYYMMDD.tar.xz with adjacent .gpgsig")
	parser.add_argument("--binpkg", type=Path, action="append", default=[], help="trusted category/package/file.gpkg.tar")
	parser.add_argument("--output", required=True, type=Path, help="new local .iso file")
	args = parser.parse_args()
	os.environ.pop("SOURCE_DATE_EPOCH", None)
	os.environ.update(LC_ALL="C", TZ="UTC")
	os.umask(0o022)
	try:
		build(args)
	except (OSError, ValueError, subprocess.CalledProcessError) as err:
		sys.exit(f"LiveGUI build failed: {err}")


if __name__ == "__main__":
	main()
