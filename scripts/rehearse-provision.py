#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Format fresh images, reopen in a second VM, and cross-check with util-linux."""
import argparse
import itertools
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile


def check(args, directory, fs, stack, loader, table, sector):
	image = directory / "trial.raw"
	key = directory / "secret"
	cmd = [args.awaken, "provision", "--json", "--apply", "--disk-size", "8GiB",
		"--output", image, "--loader", loader, "--table", table,
		"--fs", fs, "--storage", stack, "--sector-size", str(sector)]
	for opt in ("kernel", "busybox", "cryptsetup", "lvm", "btrfs", "qemu", "bios", "rom_dir"):
		value = getattr(args, opt)
		if value:
			cmd.extend(["--" + opt.replace("_", "-"), value])
	if args.kvm:
		cmd.append("--kvm")
	if "luks" in stack:
		cmd.extend(["--key-file", key])
	if "lvm" in stack:
		cmd.extend(["--lv", "vg-test/lv-root", "--root-size", "4GiB"])
	if fs == "btrfs":
		cmd.extend(["--subvol", "@/root"])
	result = subprocess.run(cmd, capture_output=True)
	if key.read_bytes() in result.stdout + result.stderr:
		raise RuntimeError("guest key exposed in console output")
	if result.returncode:
		raise RuntimeError(result.stderr.decode(errors="replace"))
	report = json.loads(result.stdout)
	if not report["verified"] or report["output"] != str(image):
		raise RuntimeError("missing verification result")
	parts = report["partition_table"]["partitions"]
	expected = {"plain": fs, "lvm": "LVM2_member", "luks": "crypto_LUKS", "luks-lvm": "crypto_LUKS"}[stack]
	verify = ["sfdisk", "--verify", image]
	if sector != 512:
		verify[1:1] = ["--sector-size", str(sector)]
	subprocess.run(verify, check=True, stdout=subprocess.PIPE)
	for part, kind in zip(reversed(parts), [expected, "ext4"] + (["vfat"] if loader == "grub-efi" else [])):
		actual = subprocess.check_output(["blkid", "-p", "-O", str(part["first_lba"]*sector),
			"-S", str((part["last_lba"]-part["first_lba"]+1)*sector), "-s", "TYPE", "-o", "value", image])
		if actual.decode().strip() != kind:
			raise RuntimeError(f"expected {kind}, got {actual!r}")
	print("PASS", fs, stack, loader, table, sector, flush=True)


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	for opt in ("awaken", "kernel", "busybox", "cryptsetup", "lvm", "btrfs", "qemu", "bios", "rom-dir"):
		parser.add_argument("--"+opt, required=opt in ("awaken", "kernel", "busybox"))
	parser.add_argument("--kvm", action="store_true")
	args = parser.parse_args()
	variants = [("grub-efi", "gpt", 512), ("grub-bios", "mbr", 512),
		("extlinux", "mbr", 4096), ("grub-bios", "gpt", 4096)]
	for i, (fs, stack) in enumerate(itertools.product(("ext4", "xfs", "btrfs"), ("plain", "lvm", "luks", "luks-lvm"))):
		with tempfile.TemporaryDirectory(prefix="awaken-provision-") as tmp:
			d = Path(tmp)
			with os.fdopen(os.open(d / "secret", os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), "wb") as key:
				key.write(secrets.token_hex(32).encode())
			check(args, d, fs, stack, *variants[(i+i//4) % len(variants)])


if __name__ == "__main__":
	main()
