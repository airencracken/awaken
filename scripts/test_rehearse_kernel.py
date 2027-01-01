# SPDX-License-Identifier: GPL-3.0-only
"""Fast fixture and serial-console checks without a VM or a physical disk."""
import argparse
import contextlib
import hashlib
import io
import json
import lzma
import os
from pathlib import Path
import runpy
import shutil
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

lab = runpy.run_path(str(Path(__file__).with_name("rehearse-kernel.py")))
storage = lab["storage"]
FS = "6d880951-1bad-412c-8da3-50e549ee5ca1"
OUTER = "eb880951-1bad-412c-8da3-50e549ee5ca2"


class Storage(unittest.TestCase):
	def test_check_mapped_root(self):
		with tempfile.TemporaryDirectory() as tmp:
			tree = Path(tmp)
			info = dict(mode="custom", filesystem="ext4", initramfs="dracut", encrypted=True)
			for lv, expected in (("", "luks"), ("kestrel/root", "luks-lvm"), ("wrong/root", "luks-lvm")):
				cmd = lab["check_mapped_root"](tree, info | dict(logical_volume=lv))
				subprocess.run(["sh", "-n"], input=cmd, text=True, check=True)
				match = json.loads((tree / "storage.json").read_text())
				wrong = json.loads((tree / "mismatch.json").read_text())
				self.assertEqual(match["storage"], expected)
				self.assertIn("--probe",cmd)
				self.assertIn("crypto_LUKS",cmd)
				self.assertEqual(match.get("lv", ""), lv)
				self.assertNotEqual(match, wrong)
				self.assertLess(cmd.index("storage_layers"), cmd.index("GUIDE-STACK-PASS"))
				self.assertLess(cmd.index("test ! -e /blocked.json"), cmd.index("DISK-REJECT-PASS"))

	def test_distinct_layers(self):
		info = dict(mode="custom", filesystem="ext4", encrypted=True, logical_volume="vg-test/lv-root")
		for generator in ("genkernel", "dracut"):
			uid, setup = storage(dict(info, initramfs=generator, root_device="UUID="+FS, luks_uuid=OUTER))
			self.assertEqual(uid, FS)
			self.assertNotIn("by-uuid",setup)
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

	def test_mount_probe_fails_closed(self):
		script = lab["CHECK_MOUNT"] + """
findmnt() {
	case "$5" in
		UUID) echo "$reported" ;;
		MAJ:MIN) echo 1:3 ;;
		*) return 1 ;;
	esac
}
readlink() { echo /sys/mock/null; }
blkid() { echo expected; }
check_mount / expected
"""
		for reported, success in (("expected", True), ("wrong", False), ("", False)):
			with self.subTest(reported=reported):
				r = subprocess.run(["sh"], input=script, text=True, capture_output=True,
					env=dict(os.environ, reported=reported))
				self.assertEqual(r.returncode == 0, success, r)
				self.assertEqual("directly" in r.stdout, reported == "")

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
			args = SimpleNamespace(image=None, arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs",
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
		for mapped, image in ((False, False), (True, False), (False, True)):
			with self.subTest(mapped=mapped, image=image), tempfile.TemporaryDirectory() as tmp:
				d = Path(tmp)
				tree = d / "tree"
				tree.mkdir()
				source = d / "stage.xz"
				source.write_bytes(lzma.compress(b"test archive"))
				args = SimpleNamespace(nocloud=False, grow_root=False, image=d / "out" if image else None, user="alex", hostname="test",
					arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs",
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
				probe = (tree / "verify.start").read_text()
				self.assertEqual("wait_for_ipv4 &&" in probe, image)
				self.assertEqual("/mnt/etc/local.d/awaken.start" in install, not image)
				if image:
					self.assertLess(install.index("umount /mnt/awaken-lab"), install.index("echo PROVISION-PASS"))
					self.assertIn("/awaken-lab/verify", probe)
					self.assertIn("id alex", probe)

	def test_guest_package_workflow(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			args = SimpleNamespace(image=None, arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs",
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
			args = SimpleNamespace(image=None, arise=d / "arise", repository=d / "repo", binpkgs=d / "binpkgs")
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
				(["--nocloud"], "requires --image"),
				(["--grow-root"], "requires --nocloud"),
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

	def test_serial_kernel_message_before_newline(self):
		confirm = lab["confirm"]
		markers = [b"STAGE3-PASS"]
		log = b"STAGE3-PASS[   20.513603] EXT4-fs (vdd): unmounting filesystem\r\n\r\n"
		confirm(log, markers)
		for bad in (b"missing "+log, b"STAGE3-PASS[failed]\n", b"STAGE3-PASS extra\n"):
			with self.assertRaisesRegex(RuntimeError, "STAGE3-PASS"):
				confirm(bad, markers)

	def test_failed_service_blocks_openrc_pass(self):
		markers = [b"OPENRC-PASS"]
		lab["confirm"](b"[ ok ]\r\nOPENRC-PASS\r\n", markers)
		for status in (b"[ !! ]", b"[ \x1b[31m!!\x1b[0m ]"):
			with self.assertRaisesRegex(RuntimeError, "failed service"):
				lab["confirm"](status + b"\r\nOPENRC-PASS\r\n", markers)

	def test_image_layout(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			key = d / "login.pub"
			key.write_text("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFh\n")
			args = SimpleNamespace(nocloud=False, grow_root=False, user="tester", hostname="server-1", image=d / "out",
				authorized_key=key, stage3=d / "stage", package=None, allow_root_key=False)
			info = dict(root_device="UUID="+FS, filesystem="ext4")
			for fs in ("ext4", "btrfs", "xfs"):
				lab["image_settings"](args, info | dict(filesystem=fs))
				mount = dict(filesystem=fs, subvolume="@/root" if fs == "btrfs" else "")
				for packages in (True, False):
					probe = lab["probe_script"](mount, packages)
					subprocess.run(["sh", "-n"], input=probe, text=True, check=True)
					self.assertEqual("/dev/vdb" in probe, packages)
					self.assertEqual("subvol=@/root" in probe, fs == "btrfs")
			key.write_text("-----BEGIN OPENSSH PRIVATE KEY-----")
			with self.assertRaises(ValueError):
				lab["login_key"](key)
			key.write_bytes(args.login_key)
			for change in (dict(encrypted=True), dict(logical_volume="vg/lv"), dict(root_device="/dev/vda"), dict(filesystem="f2fs")):
				with self.subTest(change=change), self.assertRaises(ValueError):
					lab["image_settings"](args, info | change)
			for user in ("root", "abc;reboot", "-h", "$(id)"):
				with self.subTest(user=user), self.assertRaises(ValueError):
					lab["image_settings"](SimpleNamespace(**(vars(args) | dict(user=user))), info)
			args.image.mkdir()
			with self.assertRaisesRegex(ValueError, "new image"):
				lab["image_settings"](args, info)
			for package in (False, True):
				target = d / str(package)
				tree = target / "tree"
				tree.mkdir(parents=True)
				args.package = ["app-arch/lz4"] if package else None
				args.allow_root_key = package
				disks = [target / name for name in ("root", "boot", "esp", "archive")]
				if package:
					disks.append(target / "work")
				command = lab["image_install"](args, tree, disks, FS, "ABCD-1234")
				subprocess.run(["sh", "-n"], input=command, text=True, check=True)
				self.assertIn("> /dev/vdf" if package else "> /dev/vde", command)
				self.assertEqual("--allow-root-key" in command, package)
				self.assertEqual(disks[-1].name, "stage4.tar")

	def test_image_profile(self):
		review = lab["image_profile"]
		info = dict(mode="custom", filesystem="btrfs", subvolume="@/root", initramfs="maize")
		base = dict(schema="awaken.machine/v1", user="alex", hostname="kestrel", kernel="custom",
			filesystem="btrfs", subvolume="@/root", initramfs="maize", storage="plain",
			loader="grub-efi", network="dhcp", login="nocloud", session="console")

		def read(machine, user=None):
			args = SimpleNamespace(image=True, user=user, hostname=None, nocloud=False, profile="machine.json",
				awaken="awaken", package=None, allow_root_key=False, grow_root=True)
			data = SimpleNamespace(stdout=json.dumps(dict(machine=machine)))
			with mock.patch.dict(review.__globals__, run=mock.Mock(return_value=data)):
				review(args, info)
			return args

		with tempfile.TemporaryDirectory() as tmp:
			tree = Path(tmp) / "tree"
			tree.mkdir()
			disks = [tree.parent / name for name in ("root", "boot", "esp", "archive")]
			args = read(base)
			self.assertEqual((args.hostname, args.user, args.nocloud), ("kestrel", "alex", True))
			command = lab["image_install"](args, tree, disks, FS, "1234-ABCD")
			self.assertIn("--profile /machine.json --grow-root", command)
			self.assertNotIn("--hostname", command)
			self.assertEqual(json.loads((tree / "machine.json").read_text()), base | dict(hostname="awaken-template"))
			args.stage3 = tree.parent / "source.xz"
			args.stage3.write_bytes(lzma.compress(b"fixture"))
			args.sha512 = hashlib.sha512(args.stage3.read_bytes()).hexdigest()
			prepare = lab["stage3_guest"]
			with mock.patch.dict(prepare.__globals__, run=mock.Mock()):
				commands = prepare(tree.parent, args, disks[:3], tree, info, FS, OUTER, "1234-ABCD")
			check = "awaken guide --profile /machine.json --target /mnt --stage3"
			self.assertLess(commands.index(check), commands.index("tar -xf"))
			with self.assertRaisesRegex(ValueError, "requires OpenRC"):
				read(base | dict(login="ssh", init="systemd"))
			ssh = read(base | dict(login="ssh"))
			self.assertFalse(ssh.nocloud)
			self.assertEqual(ssh.machine["hostname"], "kestrel")
		for bad in (dict(loader="extlinux"), dict(storage="lvm"), dict(login="console"),
				dict(network="offline"), dict(initramfs="dracut"), dict(subvolume="@"), dict(kernel="binary")):
			with self.subTest(bad=bad), self.assertRaises(ValueError):
				read(base | bad)
		with self.assertRaises(ValueError):
			read(base, "override")

	def test_cloud_image_defers_identity(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			tree = d / "tree"
			tree.mkdir()
			source = d / "source.xz"
			source.write_bytes(lzma.compress(b"fixture"))
			args = SimpleNamespace(user="tester", hostname="guest-one", image=d / "out",
				nocloud=True, grow_root=True, package=None, allow_root_key=True,
				stage3=source, sha512=hashlib.sha512(source.read_bytes()).hexdigest())
			disks = [d / name for name in ("root", "boot", "esp")]
			prepare = lab["stage3_guest"]
			with mock.patch.dict(prepare.__globals__, run=mock.Mock()):
				commands = prepare(d, args, disks, tree, dict(filesystem="ext4"), FS, OUTER, "1234-ABCD")
			self.assertIn("awaken plan --target /mnt", commands)
			cmd = lab["image_install"](args, tree, disks, FS, "1234-ABCD")
			subprocess.run(["sh", "-n"], input=cmd, text=True, check=True)
			subprocess.run(["sh", "-n", tree / "verify.start"], check=True)
			self.assertIn("--nocloud --grow-root --allow-root-key", cmd)
			self.assertNotIn("guest-one", cmd)
			self.assertNotIn("--authorized-key", cmd)
			self.assertFalse((tree / "login.pub").exists())
			self.assertIn("GROW-PASS", (tree / "verify.start").read_text())

	def test_cloud_trial_grows_only_the_copy(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			args = SimpleNamespace(qcow2=False, image=d / "out", firmware="firmware", package=None, nocloud=True, grow_root=True)
			image, stage, trial, seed = [d / name for name in ("gentoo.raw", "stage4.tar", "trial.raw", "seed.img")]
			for path in (image, stage, trial, seed):
				path.write_bytes(b"test")
			publish = lab["verify_and_publish"]
			def boot(args, disks, options, expected):
				self.assertEqual(disks, [trial])
				self.assertEqual(trial.stat().st_size, 4 + (512 << 20))
				self.assertTrue(any(str(seed) in arg and "readonly=on" in arg for arg in options))
				self.assertIn(b"GROW-PASS", expected)
			with mock.patch.dict(publish.__globals__, vm=boot):
				publish(args, d, image, stage, trial)
			self.assertEqual((args.image / "gentoo.raw").stat().st_size, 4)
			self.assertEqual((args.image / "seed.img").stat().st_mode & 0o777, 0o600)
			self.assertIn("  seed.img", (args.image / "SHA512SUMS").read_text())

	def test_stage4_login_and_identity(self):
		args = SimpleNamespace(nocloud=False, user="alex", login_key=b"public key\n", hostname="test", allow_root_key=False)
		login = "home/alex/.ssh/authorized_keys"
		root = "root/.ssh/authorized_keys"
		required = {login: args.login_key, "etc/hostname": b"test\n", "etc/fstab": b"mounts",
			"boot/efi/EFI/BOOT/BOOTX64.EFI": b"loader"}
		with tempfile.TemporaryDirectory() as tmp:
			path = Path(tmp) / "stage4.tar"

			def check(entries):
				with tarfile.open(path, "w") as archive:
					for name, data in entries.items():
						item = tarfile.TarInfo("./"+name)
						item.size = len(data)
						archive.addfile(item, io.BytesIO(data))
				lab["trim_tar"](path, args)

			check(required)
			for unexpected in ("etc/machine-id", "etc/local.d/awaken.start", "awaken-lab/arise",
					"etc/ssh/ssh_host_ed25519_key", root, login, "etc/hostname"):
				with self.subTest(name=unexpected), self.assertRaises(ValueError):
					check(required | {unexpected: b"unexpected"})
			args.allow_root_key = True
			with self.assertRaisesRegex(ValueError, "missing required"):
				check(required)
			check(required | {root: args.login_key})
			args.nocloud = True
			del required[login]
			required.update({"etc/hostname": b"awaken-template\n", "etc/awaken-cloud.json": b"policy",
				"etc/init.d/awaken-cloud": b"service", "usr/local/libexec/awaken": b"binary"})
			check(required)
			for name in (login, root, "var/lib/awaken-cloud/keys/alex", "var/lib/awaken-cloud/instance.json"):
				with self.subTest(name=name), self.assertRaises(ValueError):
					check(required | {name: args.login_key})

	def test_tar_disk_padding(self):
		with tempfile.TemporaryDirectory() as tmp:
			path = Path(tmp) / "stage4.tar"
			with tarfile.open(path, "w") as archive:
				item = tarfile.TarInfo("last")
				item.size = 1024
				archive.addfile(item, io.BytesIO(bytes(1024)))
			lab["trim_tar"](path)
			self.assertEqual(path.stat().st_size, 512+1024+1024)
			with tarfile.open(path) as archive:
				self.assertEqual(archive.extractfile("last").read(), bytes(1024))
			with path.open("r+b") as f:
				f.truncate(512+1024+512)
			with self.assertRaises(ValueError):
				lab["trim_tar"](path)

	@unittest.skipUnless(shutil.which("sfdisk"), "GPT test requires sfdisk")
	def test_disk_layout(self):
		with tempfile.TemporaryDirectory() as tmp:
			d = Path(tmp)
			image = d / "gentoo.raw"
			parts = [d / name for name in ("efi", "boot", "root")]
			for index, part in enumerate(parts, 1):
				part.write_bytes(bytes([index]) * (index << 20))
			lab["assemble"](image, parts)
			layout = json.loads(subprocess.check_output(["sfdisk", "--json", image]))["partitiontable"]
			self.assertEqual(layout["label"], "gpt")
			rows = layout["partitions"]
			self.assertEqual(len(rows), 3)
			self.assertEqual(rows[0]["type"].upper(), "C12A7328-F81F-11D2-BA4B-00A0C93EC93B")
			with image.open("rb") as disk:
				for row, part in zip(rows, parts):
					disk.seek(row["start"] * 512)
					self.assertEqual(disk.read(row["size"] * 512), part.read_bytes())
			with self.assertRaises(FileExistsError):
				lab["assemble"](image, parts)

	def test_wait_for_dhcp(self):
		# Use a shell function to advance virtual time on each sleep.
		script = lab["WAIT_FOR_IPV4"] + """
seconds=0
sleep() { seconds=$((seconds+1)); }
ip() { if [ "$seconds" -ge "$LEASE" ]; then echo "inet 10.0.2.15/24"; fi; }
wait_for_ipv4
status=$?
echo "$seconds"
exit "$status"
"""
		for delay, elapsed, status in ((0, 0, 0), (4, 4, 0), (29, 29, 0), (60, 30, 1)):
			probe = subprocess.run(["sh", "-c", script], env=dict(LEASE=str(delay)), text=True, capture_output=True, timeout=5)
			self.assertEqual(probe.returncode, status)
			self.assertEqual(probe.stdout.splitlines()[-1], str(elapsed))
			if status:
				self.assertIn("No global IPv4", probe.stdout)

	def test_publish_only_after_boot(self):
		publish = lab["verify_and_publish"]
		for scenario in ("failed boot", "late destination", "success"):
			with self.subTest(scenario=scenario), tempfile.TemporaryDirectory() as tmp:
				d = Path(tmp)
				dest = d / "out"
				args = SimpleNamespace(qcow2=False, nocloud=False, image=dest, firmware="firmware", package=["app-arch/lz4"])
				artifacts = [d / "gentoo.raw", d / "stage4.tar"]
				for path in artifacts:
					path.write_bytes(path.name.encode())
				def boot(args, disks, options, expected):
					self.assertEqual(disks, [d / "trial.raw"])
					self.assertIn(b"ARISE-PASS", expected)
					self.assertIn("user,id=nic,restrict=on", options)
					self.assertIn("virtio-net-pci,netdev=nic,romfile=", options)
					if scenario == "failed boot":
						lab["confirm"](b"MOUNTS-PASS\nOPENRC-PASS\n", expected)
					if scenario == "late destination":
						dest.mkdir()

				with mock.patch.dict(publish.__globals__, vm=boot):
					if scenario == "failed boot":
						with self.assertRaisesRegex(RuntimeError, "NETWORK-PASS"):
							publish(args, d, *artifacts, d / "trial.raw")
						self.assertFalse(dest.exists())
					elif scenario == "late destination":
						with self.assertRaises(FileExistsError):
							publish(args, d, *artifacts, d / "trial.raw")
						self.assertEqual(list(dest.iterdir()), [])
					else:
						publish(args, d, *artifacts, d / "trial.raw")
						self.assertEqual(dest.stat().st_mode & 0o777, 0o700)
						sums = (dest / "SHA512SUMS").read_text().splitlines()
						for path in artifacts:
							data = (dest / path.name).read_bytes()
							self.assertEqual(data, path.name.encode())
							self.assertIn(hashlib.sha512(data).hexdigest()+"  "+path.name, sums)

	def test_console(self):
		program = 'print("Enter passphrase for /dev/vda: ", end="", flush=True); key = input(); '
		with contextlib.redirect_stdout(io.StringIO()) as output:
			log = lab["console"]([sys.executable, "-c", program + 'print("unlocked" if key else "failed")'], True)
			self.assertIn(b"unlocked", log)
			with self.assertRaisesRegex(RuntimeError, "echoed"):
				lab["console"]([sys.executable, "-c", program + 'print(key)'], True)
			with self.assertRaisesRegex(RuntimeError, "QEMU exited with status 7"):
				lab["console"]([sys.executable, "-c", "exit(7)"], False)
			with self.assertRaisesRegex(RuntimeError, "prompt"):
				lab["console"]([sys.executable, "-c", 'print("ROOT-PASS")'], True)
		self.assertNotIn(lab["TEST_KEY"], output.getvalue())


if __name__ == "__main__":
	unittest.main()
