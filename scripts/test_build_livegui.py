# SPDX-License-Identifier: GPL-3.0-only
from pathlib import Path
import runpy
import struct
import subprocess
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import patch

live = runpy.run_path(str(Path(__file__).with_name("build-livegui.py")))


def elf(*types):
	header = bytearray(64)
	header[:6] = b"\x7fELF\x02\x01"
	struct.pack_into("<HH", header, 16, 2, 62)
	struct.pack_into("<Q", header, 32, 64)
	struct.pack_into("<HH", header, 54, 56, len(types))
	return header + b"".join(struct.pack("<I52x", x) for x in types)


class LiveKit(unittest.TestCase):
	def setUp(self):
		tmp = TemporaryDirectory()
		self.addCleanup(tmp.cleanup)
		self.dir = Path(tmp.name)
		self.args = SimpleNamespace(tools=self.dir, stage3=None, snapshot=None,
			helpers=None, codex_package=None, **dict.fromkeys(live["AGENTS"]), binpkg=[], output=self.dir/"kit.iso")
		for name in ("arise", "awaken", "maize"):
			(self.dir/name).write_bytes(elf(1))
		self.iso = self.dir/"base.iso"
		self.iso.write_bytes(b"original")
		(self.dir/"base.iso.asc").write_bytes(b"signature")

	def test_offline_payload_is_outside_ram_overlay(self):
		pkg = self.dir/"app-arch/lz4/lz4-1.gpkg.tar"
		pkg.parent.mkdir(parents=True)
		pkg.write_bytes(b"test")
		self.args.binpkg = [pkg]
		tree = self.dir/"tree"
		live["payload"](self.args, tree, None, self.iso)
		self.assertFalse((tree/"awaken/codex").exists())
		self.assertFalse((tree/"updates/usr/local/bin/codex").exists())
		self.assertNotIn("Codex", (tree/"awaken/README.txt").read_text())
		self.assertEqual((tree/"awaken/binpkgs/app-arch/lz4/lz4-1.gpkg.tar").read_bytes(), b"test")
		self.assertFalse(list((tree/"updates").rglob("*.tar")))
		self.assertIn("Exec=/usr/local/bin/awaken guide --tui",
			(tree/"updates/usr/share/applications/awaken-guide.desktop").read_text())
		for name in ("arise", "awaken", "maize"):
			self.assertEqual((tree/"updates/usr/local/bin"/name).stat().st_mode & 0o777, 0o755)
		subprocess.run(["sha256sum", "--quiet", "-c", "SHA256SUMS"], cwd=tree/"awaken", check=True)

	def test_agent_inputs_are_independent_and_pinned(self):
		(self.dir/"credentials.json").write_text("private")
		for name, (title, version, _) in live["AGENTS"].items():
			with self.subTest(name=name):
				setattr(self.args, name, self.iso)
				with self.assertRaisesRegex(ValueError, title):
					live["payload"](self.args, self.dir/("bad-"+name), None, self.iso)
				tree = self.dir/name
				with patch.dict(live["AGENTS"], {name: (title, version, live["digest"](self.iso))}):
					live["payload"](self.args, tree, None, self.iso)
				self.assertEqual(list((tree/"awaken/bin").iterdir()), [tree/"awaken/bin"/name])
				self.assertEqual((tree/"awaken/bin"/name).stat().st_mode & 0o777, 0o755)
				self.assertFalse(list(tree.rglob("credentials.json")))
				wrapper = (tree/"updates/usr/local/bin"/name).read_text()
				self.assertIn("/run/initramfs/live/awaken/bin/"+name, wrapper)
				self.assertIn('exec "$cli" "$@"', wrapper)
				desktop = (tree/"updates/usr/share/applications"/(name+".desktop")).read_text()
				self.assertIn("Exec=/usr/local/bin/"+name, desktop)
				self.assertIn(title, (tree/"awaken/README.txt").read_text())
				subprocess.run(["sha256sum", "--quiet", "-c", "SHA256SUMS"], cwd=tree/"awaken", check=True)
				setattr(self.args, name, None)

	def test_codex_rejects_unverified_input_before_extraction(self):
		self.args.codex_package = self.iso
		with patch("subprocess.run") as run, self.assertRaisesRegex(ValueError, "official Codex"):
			live["payload"](self.args, self.dir/"tree", None, self.iso)
		run.assert_not_called()

	def test_codex_stays_on_media_and_excludes_adjacent_secrets(self):
		pkg = self.dir/"release"
		(pkg/"bin").mkdir(parents=True)
		(pkg/"bin/codex").write_bytes(elf(1))
		(pkg/"bin/codex").chmod(0o755)
		archive = self.dir/"package.tar"
		subprocess.run(["tar", "-cf", archive, "-C", pkg, "bin"], check=True)
		(self.dir/"auth.json").write_text("do not copy")
		self.args.codex_package = archive
		tree = self.dir/"tree"
		with patch.dict(live["add_codex"].__globals__, CODEX_SHA256=live["digest"](archive)):
			live["payload"](self.args, tree, None, self.iso)
		self.assertFalse(list(tree.rglob("auth.json")))
		self.assertEqual((tree/"awaken/codex/bin/codex").read_bytes(), elf(1))
		wrapper = tree/"updates/usr/local/bin/codex"
		self.assertIn("/run/initramfs/live/awaken/codex/bin/codex", wrapper.read_text())
		self.assertEqual(wrapper.stat().st_mode & 0o777, 0o755)
		self.assertIn("Exec=/usr/local/bin/codex", (tree/"updates/usr/share/applications/codex.desktop").read_text())
		self.assertIn("codex logout", (tree/"updates/opt/awaken/README.txt").read_text())
		subprocess.run(["sha256sum", "--quiet", "-c", "SHA256SUMS"], cwd=tree/"awaken", check=True)

	def test_wrong_architecture_dynamic_and_symlink_rejected(self):
		src = self.dir/"arise"
		for i, data in enumerate((b"script", elf(1, 3), elf(1)[:64], elf(1).replace(b">\0", b"\xb7\0"))):
			src.write_bytes(data)
			with self.assertRaises(ValueError):
				live["binary"](src, self.dir/f"tool{i}")
		link = self.dir/"link"
		link.symlink_to(self.iso)
		with self.assertRaises(ValueError):
			live["copy_file"](link, self.dir/"copy")

	def test_require_expected_signer_and_verify_private_copy(self):
		status = "[GNUPG:] VALIDSIG SUB 2026-12-31 1798680066 0 4 0 1 8 00 "+live["WEEKLY"]+"\n"
		for i, proof in enumerate(("", status*2, status.replace(live["WEEKLY"], live["REPOSITORY"]), status)):
			d = self.dir/str(i)
			with patch("subprocess.check_output", return_value=proof) as verifier:
				def check():
					return live["authenticate"](self.iso, d, self.dir/"ring", live["WEEKLY"])
				if proof != status:
					with self.assertRaises(ValueError):
						check()
				else:
					self.assertEqual(check(), (d/"base.iso", 1798680066))
				self.assertEqual(verifier.call_args.args[0][-2:], [d/"base.iso.asc", d/"base.iso"])

	def test_both_firmware_types_and_valid_partition_table_required(self):
		report = """El Torito boot img : 1 BIOS y none
El Torito boot img : 2 UEFI y none
System area summary: MBR grub2-mbr GPT
GPT partition path : 2 /efi.img
"""
		check = live["boot_report"]
		for bad in ("BIOS", "UEFI", "/efi.img", "grub2-mbr"):
			with patch.dict(check.__globals__, xorriso=lambda *args: report.replace(bad, "")):
				with self.assertRaises(ValueError):
					check(self.iso)
		with patch.dict(check.__globals__, xorriso=lambda *args: report), \
				patch("subprocess.check_output", return_value="1 error detected."):
			with self.assertRaisesRegex(ValueError, "partition"):
				check(self.iso)

	def test_failure_leaves_no_partial_output(self):
		build = live["build"]
		def fail(args, tmp):
			(tmp/"partial").write_bytes(b"bad")
			raise ValueError("verification failed")
		before = sorted(self.dir.iterdir())
		with patch.dict(build.__globals__, assemble=fail), self.assertRaisesRegex(ValueError, "verification"):
			build(self.args)
		self.assertEqual(sorted(self.dir.iterdir()), before)
		for suffix in (".iso.sha256", ".iso"):
			p = self.args.output.with_suffix(suffix)
			p.write_bytes(b"keep")
			with self.assertRaises(FileExistsError):
				build(self.args)
			self.assertEqual(p.read_bytes(), b"keep")
