# SPDX-License-Identifier: GPL-3.0-only
import argparse
import contextlib
import io
from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import Mock, patch
import uuid

system = runpy.run_path(str(Path(__file__).with_name("rehearse-system.py")))


class TestSystemRehearsal(unittest.TestCase):
	def setUp(self):
		self.args = argparse.Namespace(awaken="awaken", busybox="box", kernel_tree="linux",
			config="guest.config", jobs=2, grub_dir=None, cryptsetup="crypt", lvm="lvm")
		self.machine = dict(storage="luks-lvm", lv="vg-test/root", filesystem="xfs",
			kernel="custom", initramfs="maize")

	def stage(self):
		return system["stage_command"](self.args, "bundle", self.machine)

	def test_fresh_identity_and_storage(self):
		def device(cmd):
			return uuid.UUID(cmd[cmd.index("--device")+1].removeprefix("UUID="))
		cmd = self.stage()
		self.assertNotEqual(device(cmd), device(self.stage()))
		for name, value in [("--cryptsetup", "crypt"), ("--lvm", "lvm"), ("--lv", "vg-test/root")]:
			self.assertEqual(cmd[cmd.index(name)+1], value)
		self.assertIn("XFS_POSIX_ACL", cmd)
		self.machine.update(storage="plain", filesystem="btrfs", subvolume="@/root")
		cmd = self.stage()
		self.assertNotIn("--cryptsetup", cmd)
		self.assertNotIn("--lvm", cmd)
		self.assertIn("@/root", cmd)

	def test_incompatible_build(self):
		self.args.lvm = None
		with self.assertRaisesRegex(ValueError, "lvm"):
			self.stage()
		self.machine.update(initramfs="dracut")
		with self.assertRaisesRegex(ValueError, "bundle"):
			self.stage()

	def test_repeat_requires_fresh_builds(self):
		base = ["--"+name+"=file" for name in
			("awaken", "profile", "busybox", "firmware", "stage3", "sha512")] + ["--repeat", "2"]
		main = system["main"]
		calls = []
		with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
			main(base+["--kernel", "linux", "--bundle", "bundle"], calls.append)
		self.assertFalse(calls)
		with contextlib.redirect_stdout(io.StringIO()):
			main(base+["--kernel-tree", "linux", "--config", "guest.config"], calls.append)
		self.assertEqual(len(calls), 2)

	def test_guest_must_boot_staged_kernel(self):
		report = {"machine": dict(hostname="guest", user="alex", filesystem="xfs"), "boot": {"release": "7.3"}}
		output = "guest\nalex\ninit\n6.18\nxfs /\next4\nvfat\n"
		with patch.dict(system["cloud"], ssh=lambda *args: subprocess.CompletedProcess([], 0, output)):
			with self.assertRaisesRegex(RuntimeError, "kernel release"):
				system["login"](1234, Path("."), report)

	def test_serial_unlock_once_and_reject_echo(self):
		args = argparse.Namespace(qemu="qemu", kvm=False, firmware="firmware", rom_dir=None)
		console, guest = Mock(), Mock()
		console.recv.side_effect = [b"Enter pass", b"phrase for /dev/vda3: ", b"token-", b"abc"]
		with patch("subprocess.Popen") as proc, patch.dict(system["cloud"], start=lambda vm: 2222), \
				patch("select.select", return_value=([console], [], [])), patch("time.sleep"):
			proc.return_value.__enter__.return_value.poll.return_value = None
			with self.assertRaisesRegex(RuntimeError, "echoed") as error:
				system["boot_serial"](args, Path("."), {}, "token-abc", console, guest)
		console.sendall.assert_called_once_with(b"token-abc\n")
		self.assertNotIn("token-abc", str(error.exception))
