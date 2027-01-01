# SPDX-License-Identifier: GPL-3.0-only
"""Test deployment evidence and disposable disks without a guest."""
import hashlib
import json
from pathlib import Path
import runpy
import shutil
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

cloud = runpy.run_path(str(Path(__file__).with_name("rehearse-cloud.py")))
builder = runpy.run_path(str(Path(__file__).with_name("rehearse-kernel.py")))


class Deployment(unittest.TestCase):
	def test_conflicting_label(self):
		original = bytes(43) + b"CIDATA     FAT16   " + bytes(512) + b"CIDATA     "
		damaged = cloud["conflicting_label"](original)
		self.assertEqual(damaged[43:54], b"WRONG      ")
		self.assertEqual(damaged[54:], original[54:])
		with self.assertRaises(ValueError):
			cloud["conflicting_label"](damaged)

	def test_loopback_only(self):
		port = cloud["forwarded_port"]
		line = "  TCP[HOST_FORWARD]   9   127.0.0.1 46427   10.0.2.15  22    0    0\r\n"
		self.assertEqual(port("Hub -1 (nic):\r\n"+line), "46427")
		for bad in ("", line*2, line.replace("127.0.0.1", "0.0.0.0"), line.replace(" 22 ", " 23 ")):
			with self.assertRaises(RuntimeError):
				port(bad)

	def test_login_and_capacity(self):
		args = SimpleNamespace(user="tester", fs="btrfs", subvol="@/root", grow_root=True)
		verify = cloud["verify"]
		original = "kestrel\ntester\nbtrfs /@/root\n11792384\n1474048 4096\n"
		self.assertEqual(verify(original, args, "kestrel")["sectors"], 11792384)
		for field, wrong in (("kestrel", "merlin"), ("tester", "root"), ("@/root", ""),
				("11792384", "8388608"), ("1474048", "1048576")):
			with self.subTest(field=field), self.assertRaises(RuntimeError):
				verify(original.replace(field, wrong), args, "kestrel")
		args.grow_root = False
		with self.assertRaises(RuntimeError):
			verify(original, args, "kestrel")
		fixed = original.replace("11792384", "8388608").replace("1474048", "1048576")
		self.assertEqual(verify(fixed, args, "kestrel")["filesystem_bytes"], 4 << 30)

	def test_failed_compare_stops_export(self):
		convert = builder["convert_disk"]
		def run(*cmd):
			if cmd[1] == "compare":
				raise subprocess.CalledProcessError(1, cmd)
		with mock.patch.dict(convert.__globals__, run=run), self.assertRaises(subprocess.CalledProcessError):
			convert(Path("gentoo.raw"))

	@unittest.skipUnless(shutil.which("qemu-img"), "requires qemu-img")
	def test_qcow2_round_trip(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			raw = d / "gentoo.raw"
			with raw.open("xb") as f:
				f.truncate(4482 << 20)
				f.seek(1 << 20)
				f.write(b"partition content")
			qcow = builder["convert_disk"](raw)
			template = cloud["template"]
			sums = d / "SHA512SUMS"
			sums.write_text("0"*128+"  gentoo.qcow2\n")
			with self.assertRaisesRegex(ValueError, "checksum"):
				template(qcow)
			sums.write_text(hashlib.sha512(qcow.read_bytes()).hexdigest()+"  gentoo.qcow2\n")
			self.assertEqual(template(qcow), "qcow2")
			trial = d / "trial.qcow2"
			subprocess.run(["qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", qcow, trial], check=True)
			args = SimpleNamespace(qcow2=True, nocloud=True, grow_root=True, firmware="OVMF.fd",
				package=None, image=d / "out")
			stage = d / "stage4.tar"
			stage.write_bytes(b"test archive")
			(d / "seed.img").write_bytes(b"test seed")
			def boot(args, disks, options, checks):
				self.assertEqual(disks, [trial])
				self.assertIn(b"GROW-PASS", checks)
				info = json.loads(subprocess.check_output(["qemu-img", "info", "--output=json", trial]))
				self.assertEqual(info["virtual-size"], 4994 << 20)
			publish = builder["verify_and_publish"]
			with mock.patch.dict(publish.__globals__, vm=boot):
				publish(args, d, raw, stage, trial)
			published = args.image / qcow.name
			self.assertEqual(template(published), "qcow2")
			self.assertEqual(published.stat().st_mode & 0o777, 0o600)
			self.assertEqual((args.image / raw.name).stat().st_size, 4482 << 20)


if __name__ == "__main__":
	unittest.main()
