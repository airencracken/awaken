# SPDX-License-Identifier: GPL-3.0-only
"""Fast fixture and serial-console checks without a VM or a disk."""
import contextlib
import hashlib
import io
import json
import lzma
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest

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
		for marker in (b"ROOT-PASS", b"OPENRC-PASS", b"SUBVOL-REJECT-PASS"):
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
