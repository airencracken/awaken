# SPDX-License-Identifier: GPL-3.0-only
"""Fast fixture and serial-console checks without a VM or a disk."""
import contextlib
import io
from pathlib import Path
import runpy
import sys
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
				dict(luks_uuid="bad"), dict(root_device="/dev/vda"), dict(filesystem="xfs")):
			with self.subTest(change=change), self.assertRaises(ValueError):
				storage(info | change)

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
