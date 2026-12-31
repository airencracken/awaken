# SPDX-License-Identifier: GPL-3.0-only
"""Fast fixture and serial-console checks without a VM or a disk."""
import argparse
import contextlib
import hashlib
import io
import json
import lzma
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

lab = runpy.run_path(str(Path(__file__).with_name("rehearse-kernel.py")))
storage = lab["storage"]
FS = "6d880951-1bad-412c-8da3-50e549ee5ca1"
OUTER = "eb880951-1bad-412c-8da3-50e549ee5ca2"


class Storage(unittest.TestCase):
	def test_distinct_layers(self):
		info = dict(mode="custom", filesystem="ext4", encrypted=True, logical_volume="vg-test/lv-root")
		for generator in ("genkernel", "dracut"):
			uid, setup = storage(dict(info, initramfs=generator, root_device="UUID="+FS, luks_uuid=OUTER))
			self.assertEqual(uid, FS)
			self.assertIn("luksFormat --uuid "+OUTER, setup)
			self.assertLess(setup.index("cryptsetup open"), setup.index("lvm vgcreate"))
			self.assertLess(setup.index("device=/dev/vg-test/lv-root"), setup.index("dd if="))
		uid, setup = storage(dict(info, initramfs="maize", root_device="UUID="+OUTER))
		self.assertIsNone(uid)
		self.assertIn("luksFormat --uuid "+OUTER, setup)

	def test_legacy_plain(self):
		uid, setup = storage(dict(mode="custom", filesystem="ext4", root_device="/dev/vda"))
		self.assertIsNone(uid)
		for cmd in ("cryptsetup", "lvm ", "dd if="):
			self.assertNotIn(cmd, setup)

	def test_bad_manifest(self):
		info = dict(mode="custom", filesystem="ext4", root_device="UUID="+FS, initramfs="dracut", encrypted=True, luks_uuid=OUTER)
		for change in (dict(luks_uuid=FS), dict(logical_volume="vg/$(touch bad)"), dict(logical_volume="../root"),
				dict(luks_uuid="bad"), dict(root_device="/dev/vda"), dict(filesystem="ext4;id"), dict(subvolume="@")):
			with self.subTest(change=change), self.assertRaises(ValueError):
				storage(info | change)

	def test_nested_subvolume(self):
		info = dict(mode="custom", filesystem="btrfs", root_device="/dev/vda")
		_, setup = storage(info | dict(subvolume="@/root"))
		self.assertLess(setup.index("mkdir -p /mnt/@"), setup.index("subvolume create /mnt/@/root"))
		self.assertLess(setup.index("umount /mnt"), setup.index("subvol=@/root"))
		self.assertNotIn("subvol", storage(info)[1])
		for subvol in ("..", "./a", "a//b", "a/../b", "/root", "@/", "a b", "$(id)", "a;id", "a\nb"):
			with self.subTest(subvol=subvol), self.assertRaises(ValueError):
				storage(info | dict(subvolume=subvol))

	def test_xfs(self):
		info = dict(mode="custom", filesystem="xfs", root_device="UUID="+FS, initramfs="dracut")
		uid, setup = storage(info)
		self.assertIn("mount -t xfs", setup)
		self.assertIn("uuid="+FS, lab["format_root"]("xfs", uid, "disk"))
		self.assertNotIn("uuid=", " ".join(lab["format_root"]("xfs", None, "disk")))

	def test_boot_mounts_use_stable_ids(self):
		for fs in ("xfs", "btrfs", "ext4"):
			info = dict(filesystem=fs, subvolume="@/root" if fs == "btrfs" else "")
			rows = [row.split() for row in lab["fstab"](info, FS, OUTER, "CAFE-1234").splitlines()]
			self.assertEqual([r[:3] for r in rows], [
				["UUID="+FS, "/", fs], ["UUID="+OUTER, "/boot", "ext4"],
				["UUID=CAFE-1234", "/boot/efi", "vfat"]])
			self.assertEqual(rows[0][3], "defaults,subvol=@/root" if fs == "btrfs" else "defaults")
			self.assertIn("umask=0077", rows[2][3])

	def test_explicit_package_targets(self):
		for cp in ("app-arch/lz4", "dev-libs/snowball-stemmer", "x11-libs/gtk+"):
			self.assertEqual(lab["package_name"](cp), cp)
		for bad in ("@world", "--help", "../pv", "-flag/pkg", "sys-apps/pv:0", "sys-apps/pv-1.2",
				"sys-apps/pv-2", "sys-apps/pv-1_rc1-r3", "sys-apps/pv\n--help", "sys-apps/pv;id", "sys-apps/$(id)"):
			with self.subTest(bad=bad), self.assertRaises(argparse.ArgumentTypeError):
				lab["package_name"](bad)

	def test_offline_inputs(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			args = SimpleNamespace(arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs",
				package=["app-arch/lz4", "dev-libs/snowball-stemmer"])
			args.arise.write_bytes(b"fixture")
			args.repository.mkdir()
			args.binpkgs.mkdir()
			(args.binpkgs / "fixture.gpkg.tar").write_bytes(b"example")
			incoming = d / "incoming"
			incoming.mkdir()
			install = lab["provisioning"](args, incoming, "/dev/vdf")
			subprocess.run(["sh", "-n"], input=install, text=True, check=True)
			self.assertEqual((incoming / "binpkgs/fixture.gpkg.tar").read_bytes(), b"example")
			guest = incoming / "awaken-lab"
			self.assertEqual((guest / "packages").read_text().splitlines(), args.package)
			for shell, script in (("bash", "install"), ("sh", "verify")):
				subprocess.run([shell, "-n", guest / script], check=True)
			args.repository = d
			with self.assertRaisesRegex(ValueError, "separate"):
				lab["provisioning"](args, incoming, "/dev/vdf")

	def test_stage3_guest_disks(self):
		for mapped in (False, True):
			with self.subTest(mapped=mapped), tempfile.TemporaryDirectory() as tmp:
				d = Path(tmp)
				tree = d / "tree"
				tree.mkdir()
				source = d / "stage.xz"
				source.write_bytes(lzma.compress(b"test archive"))
				args = SimpleNamespace(arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs",
					package=["app-arch/lz4"], stage3=source, sha512=hashlib.sha512(source.read_bytes()).hexdigest())
				args.arise.write_bytes(b"fixture")
				args.repository.mkdir()
				args.binpkgs.mkdir()
				disks = [d / name for name in ("root.raw", "boot.raw", "efi.raw")]
				if mapped:
					disks.append(d / "seed.raw")
				prepare = lab["stage3_guest"]
				# Skip formatting multi-GiB disks. Check which actual drive the
				# generated installer mounts with and without a filesystem seed.
				with mock.patch.dict(prepare.__globals__, run=mock.Mock()):
					install = prepare(d, args, disks, tree, dict(filesystem="ext4"), FS, OUTER, "1234-ABCD")
				for disk, target in (("archive.raw", "/media"), ("work.raw", "/mnt/var/tmp/arise")):
					device = "/dev/vd" + chr(ord("a") + disks.index(d / disk))
					self.assertIn(device+" "+target+" &&", install)
				self.assertLess(install.index("ln -s /proc/self/fd /dev/fd"), install.index("chroot /mnt"))
				self.assertLess(install.index("umount /mnt/var/tmp/arise"), install.index("echo PROVISION-PASS"))
				subprocess.run(["sh", "-n"], input=install, text=True, check=True)
				subprocess.run(["sh", "-n", tree / "verify.start"], check=True)

	def test_guest_package_workflow(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			args = SimpleNamespace(arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs",
				package=["app-arch/lz4", "dev-libs/snowball-stemmer"])
			args.repository.mkdir()
			args.binpkgs.mkdir()
			args.arise.write_text("""#!/bin/bash
echo "$*"
case "$1 $2" in
	'installed --has') exit "$HAS" ;;
	'installed --check') exit "$CHECK" ;;
esac
case " $* " in
	' index ') exit "$INDEX" ;;
	*' --pretend '*) exit "$PREVIEW" ;;
	*' --approve-plan '*) exit "$APPLY" ;;
	*) exit 2 ;;
esac
""")
			lab["provisioning"](args, d / "incoming", "/dev/vdf")
			guest = d / "incoming/awaken-lab"

			def simulate(script, **overrides):
				# Redirect only the guest paths. Run the generated control flow with
				# a stand-in CLI, including the distinction between absent and error.
				source = (guest / script).read_text().replace("/awaken-lab", ".").replace("/var/lib/portage/world", "world")
				env = dict(HAS="1", INDEX="0", PREVIEW="0", APPLY="0", CHECK="0") | overrides
				return subprocess.run(["bash" if script == "install" else "sh", "-c", source],
					cwd=guest, env=env, capture_output=True, text=True)

			for fault in (dict(HAS="0"), dict(HAS="2"), dict(INDEX="1"), dict(PREVIEW="1")):
				with self.subTest(fault=fault):
					result = simulate("install", **fault)
					self.assertNotEqual(result.returncode, 0)
					self.assertNotIn("--approve-plan", result.stdout)
			self.assertNotEqual(simulate("install", APPLY="1").returncode, 0)
			result = simulate("install")
			self.assertEqual(result.returncode, 0, result.stderr)
			plans = result.stdout.splitlines()[-2:]
			for row, option in zip(plans, ("--pretend --save-plan", "--approve-plan"), strict=True):
				self.assertIn("--usepkgonly --binpkg-respect-use", row)
				self.assertIn(option+" ./plan.json install "+" ".join(args.package), row)
			world = guest / "world"
			world.write_text(args.package[0]+"\n")
			missing = simulate("verify", HAS="0")
			self.assertNotEqual(missing.returncode, 0)
			self.assertIn("Missing world entry for dev-libs/snowball-stemmer", missing.stdout)
			self.assertNotIn("ARISE-PASS", missing.stdout)
			world.write_text((guest / "packages").read_text())
			self.assertNotIn("ARISE-PASS", simulate("verify", HAS="0", CHECK="1").stdout)
			self.assertIn("ARISE-PASS", simulate("verify", HAS="0").stdout)
			(guest / "packages").write_text("")
			self.assertNotIn("ARISE-PASS", simulate("verify", HAS="0").stdout)

	def test_reject_unbounded_fixtures(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			args = SimpleNamespace(arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs")
			args.arise.write_bytes(b"fixture")
			args.repository.mkdir()
			args.binpkgs.mkdir()
			with (args.binpkgs / "huge.gpkg.tar").open("wb") as f:
				f.truncate(257 << 20)
			with self.assertRaisesRegex(ValueError, "256 MiB"):
				lab["provisioning"](args, d / "first", "/dev/vdf")
			os.mkfifo(args.repository / "pipe")
			with self.assertRaisesRegex(ValueError, "regular file"):
				lab["provisioning"](args, d / "second", "/dev/vdf")

	def test_stage3_digest(self):
		with tempfile.TemporaryDirectory() as tmp:
			source = Path(tmp) / "stage3.tar.xz"
			tar = Path(tmp) / "stage3.tar"
			data = b"archive" * 200000
			source.write_bytes(lzma.compress(data))
			for digest in ("", "0"*128, "z"*128):
				with self.assertRaises(ValueError):
					lab["unpack_stage3"](source, digest, tar)
				self.assertFalse(tar.exists())
			digest = hashlib.sha512(source.read_bytes()).hexdigest()
			self.assertEqual(lab["unpack_stage3"](source, digest.upper(), tar), hashlib.sha512(data).hexdigest())
			self.assertEqual(tar.read_bytes(), data)

	def test_reject_stage3_before_launch(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			(d / "awaken.json").write_text(json.dumps(dict(mode="custom", filesystem="xfs", root_device="/dev/vda")))
			archive = d / "invalid.tar.xz"
			archive.write_bytes(b"invalid")
			cmd = [sys.executable, lab["__file__"], "--bundle", d, "--awaken", archive,
				"--busybox", archive, "--firmware", archive, "--qemu", "must-not-run"]
			for args, expected in (
				(["--stage3", archive], "together"),
				(["--package", "sys-apps/pv"], "together"),
				(["--package", "sys-apps/pv-2"], "unversioned"),
				(["--stage3", archive, "--sha512", "0"*128, "--arise", archive], "together"),
				(["--sha512", "0"*128], "together"),
				(["--stage3", archive, "--sha512", "0"*128], "mismatch"),
				(["--stage3", archive, "--sha512", hashlib.sha512(b"invalid").hexdigest()], "invalid or truncated"),
			):
				with self.subTest(expected=expected):
					r = subprocess.run(cmd + args, text=True, capture_output=True)
					self.assertEqual(r.returncode, 2, r.stderr)
					self.assertIn(expected, r.stderr)

	def test_requires_all_guest_confirmations(self):
		log = b"STAGE3-PASS\r\nINSTALL-PASS\r\n"
		lab["confirm"](log, [b"INSTALL-PASS", b"STAGE3-PASS"])
		for marker in (b"ROOT-PASS", b"OPENRC-PASS", b"SUBVOL-REJECT-PASS", b"MOUNTS-PASS", b"PROVISION-PASS", b"ARISE-PASS"):
			with self.assertRaisesRegex(RuntimeError, marker.decode()):
				lab["confirm"](log + b"missing " + marker + b"\n", [b"INSTALL-PASS", marker])

	def test_failed_service_blocks_openrc_pass(self):
		markers = [b"OPENRC-PASS"]
		lab["confirm"](b"[ ok ]\r\nOPENRC-PASS\r\n", markers)
		for status in (b"[ !! ]", b"[ \x1b[31m!!\x1b[0m ]"):
			with self.assertRaisesRegex(RuntimeError, "failed service"):
				lab["confirm"](status + b"\r\nOPENRC-PASS\r\n", markers)

	def test_console(self):
		program = 'print("Enter passphrase for /dev/vda: ", end="", flush=True); key = input(); '
		with contextlib.redirect_stdout(io.StringIO()) as output:
			log = lab["console"]([sys.executable, "-c", program + 'print("unlocked" if key else "failed")'], True)
			self.assertIn(b"unlocked", log)
			with self.assertRaisesRegex(RuntimeError, "echoed"):
				lab["console"]([sys.executable, "-c", program + 'print(key)'], True)
			with self.assertRaisesRegex(RuntimeError, "prompt"):
				lab["console"]([sys.executable, "-c", 'print("ROOT-PASS")'], True)
		self.assertNotIn(lab["TEST_KEY"], output.getvalue())


if __name__ == "__main__":
	unittest.main()
