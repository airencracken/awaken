# SPDX-License-Identifier: GPL-3.0-only
import argparse
import contextlib
import io
import json
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch
import uuid

system = runpy.run_path(str(Path(__file__).with_name("rehearse-system.py")))
trial = system["interrupted"]


class TestInterruptedInstall(unittest.TestCase):
	def test_cli_opt_in(self):
		base = ["--"+name+"=file" for name in
			("awaken", "profile", "busybox", "firmware", "stage3", "sha512", "bundle", "kernel")]
		calls = []
		with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
			system["main"](base, calls.append)
			with self.assertRaises(SystemExit):
				system["main"](base+["--interrupt"], calls.append)
			system["main"](base+["--interrupt", "--arise=a", "--cryptsetup=c", "--lvm=l"], calls.append)
		self.assertEqual([a.interrupt for a in calls], [False, True])

	def test_guest_settings(self):
		machine = dict(storage="luks-lvm", filesystem="xfs", loader="grub-efi", network="dhcp", init="openrc")
		boot = dict(release="7.3-gentoo", directory="boot/awaken-012a")
		layout = trial["settings"](dict(machine=machine, boot=boot))
		self.assertEqual(layout, "vg0/root 7.3-gentoo boot/awaken-012a openrc")
		for bad in [dict(storage="plain"), dict(lv="bad/../lv"), dict(lv="a/b\nother"), dict(network="none")]:
			with self.assertRaises(ValueError):
				trial["settings"](dict(machine=machine | bad, boot=boot))
		for bad in [dict(directory="boot/../etc"), dict(release="../release")]:
			with self.assertRaises(ValueError):
				trial["settings"](dict(machine=machine, boot=boot | bad))

	def test_no_ambiguous_disk_or_unknown_phase(self):
		with tempfile.TemporaryDirectory() as tmp, patch("subprocess.check_output") as run:
			d = Path(tmp)
			for phase in ("other", "interrupt"):
				with self.assertRaises(ValueError):
					(d/"disk.raw").touch(exist_ok=True)
					trial["guest"](None, d, None, phase, "")
			with (d/"disk.raw").open("wb") as f:
				f.truncate(8 << 30)
			(d/"extra").hardlink_to(d/"disk.raw")
			with self.assertRaises(ValueError):
				trial["guest"](None, d, None, "restore", "")
			run.assert_not_called()

	def test_evidence_must_be_complete_and_from_target(self):
		parse = trial["parse_console"]
		check = dict(id="driver-firmware", status="observed", detail="awaken-rehearsal.bin")
		report = dict(schema="gentooling.readiness/v1", target="/mnt", scope="drivers", blocked=False, checks=[check])
		def evidence(r):
			return b"TRIAL-REPORT supplied\r\n"+json.dumps(r).encode()+b"\r\n"
		pass_line = b"TRIAL-PASS restore\r\n"
		valid = evidence(report)
		parse(valid+pass_line, "restore")
		for log in [valid, pass_line, valid*2+pass_line, valid+pass_line*2,
				valid+b"TRIAL-FAIL private\n"+pass_line, b"TRIAL-REPORT supplied\nprivate\n"+pass_line,
				evidence(report | dict(target="/"))+pass_line,
				evidence(report | dict(checks=[{}]))+pass_line,
				evidence(report | dict(checks=[check | dict(status="review")]))+pass_line]:
			with self.assertRaises(RuntimeError) as err:
				parse(log, "restore")
			self.assertNotIn("private", str(err.exception))

	def test_advisories_must_guide_the_operator(self):
		c = dict(id="efi", status="review", detail="/boot/efi/EFI")
		r = dict(schema="gentooling.readiness/v1", target="/mnt", scope="resume", blocked=False, checks=[c])
		expected = [("efi", "review", "/boot/efi/EFI")]
		with self.assertRaises(RuntimeError):
			trial["check_report"](r, "resume", expected)
		c["next"] = "Restore the intended bootloader."
		trial["check_report"](r, "resume", expected)
		c["detail"] = "/boot/EFI"
		with self.assertRaises(RuntimeError):
			trial["check_report"](r, "resume", expected)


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
