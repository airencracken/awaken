# SPDX-License-Identifier: GPL-3.0-only
"""Exercise an interrupted installation on rehearse-system's private image."""
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess

PHASES = {
	"interrupt": (),
	"inspect": ("before-mount", "resume", "doctor", "network", "drivers"),
	"restore": ("supplied",),
	"verify": ("resume", "doctor", "network", "drivers"),
}


def settings(system):
	m, boot = system["machine"], system["boot"]
	if (m["storage"], m["filesystem"], m["loader"], m["network"]) != ("luks-lvm", "xfs", "grub-efi", "dhcp"):
		raise ValueError("interruption rehearsal needs LUKS2, LVM, XFS, GRUB UEFI, and DHCP")
	lv = m.get("lv") or "vg0/root"
	if (not re.fullmatch(r"[A-Za-z0-9_+][A-Za-z0-9_+.-]*/[A-Za-z0-9_+][A-Za-z0-9_+.-]*", lv)
			or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9+_.-]*", boot["release"])
			or not re.fullmatch(r"boot/awaken-[0-9a-f]+", boot["directory"])
			or m["init"] not in ("openrc", "systemd")):
		raise ValueError("unsupported rehearsal layout")
	return " ".join((lv, boot["release"], boot["directory"], m["init"]))


def check_report(report, name, expected):
	if (not isinstance(report, dict) or report.get("schema") != "gentooling.readiness/v1"
			or report.get("target") != "/mnt" or report.get("scope") != name
			or not isinstance(report.get("checks"), list) or not report["checks"]):
		raise RuntimeError("unexpected target or report schema")
	for area, status, marker in expected:
		matches = [c for c in report["checks"] if c["id"] == area and marker in c["detail"]]
		if not matches or any(c["status"] != status or (status != "observed" and not c.get("next")) for c in matches):
			raise RuntimeError(f"{name} expected {area} {status}")
	blocked = any(status == "blocked" for _, status, _ in expected)
	if report.get("blocked") is not blocked or (blocked and not report.get("next")):
		raise RuntimeError(f"{name} unexpected blocker state")


def verify(phase, reports):
	fw = "driver-firmware", "review", "awaken-rehearsal.bin"
	if phase == "restore":
		check_report(reports["supplied"], "drivers", [(fw[0], "observed", fw[2])])
		return
	if phase == "interrupt":
		return
	broken = phase == "inspect"
	if broken:
		check_report(reports["before-mount"], "resume", [("mount", "blocked", "/boot ")])
	network = ("network-service", "review" if broken else "observed", "")
	expected = [network, ("kernel", "observed", "/linux"),
		("initramfs", "blocked" if broken else "observed", "/initramfs"),
		("efi", "review" if broken else "observed", "/boot/efi/EFI")]
	check_report(reports["resume"], "resume", expected)
	check_report(reports["network"], "network", [network])
	check_report(reports["doctor"], "doctor", expected + ([fw] if broken else []))
	check_report(reports["drivers"], "drivers", [fw] if broken else [])
	for name in ("drivers", "doctor"):
		if not reports[name].get("devices") or not any(
				d["live_driver"] == "virtio-pci" and d["status"] == "observed" for d in reports[name]["devices"]):
			raise RuntimeError("live VirtIO transport not matched against the target kernel")
		if not broken and any(fw[2] in c["detail"] for c in reports[name]["checks"]):
			raise RuntimeError("synthetic firmware metadata survived reboot")


def parse_console(log, phase):
	# Never propagate raw guest output, paths, or keys on error.
	if phase not in PHASES:
		raise ValueError("unknown rescue phase")
	lines = log.splitlines()
	reports = {}
	for i, line in enumerate(lines):
		if line.startswith(b"TRIAL-FAIL "):
			step = line[11:]
			if step not in (b"devices", b"unlock", b"activate", b"boot-mounts", b"firmware-fixture",
					b"withhold-files", b"restore-files", b"close", *(name.encode() for name in PHASES[phase])):
				step = b"unknown"
			raise RuntimeError(f"rescue guest failed at {step.decode()}")
		if line.startswith(b"TRIAL-REPORT "):
			label = line[13:].decode("ascii", errors="replace")
			if label not in PHASES[phase] or label in reports or i+1 >= len(lines):
				raise RuntimeError("unexpected, duplicate, or incomplete evidence")
			try:
				reports[label] = json.loads(lines[i+1])
			except ValueError:
				raise RuntimeError("malformed rescue report") from None
	if [line for line in lines if line.startswith(b"TRIAL-PASS ")] != [b"TRIAL-PASS "+phase.encode()]:
		raise RuntimeError("missing shutdown confirmation during "+phase)
	if tuple(reports) != PHASES[phase]:
		raise RuntimeError("incomplete or out-of-order evidence during "+phase)
	try:
		verify(phase, reports)
	except (KeyError, TypeError, AttributeError):
		raise RuntimeError("malformed rescue report") from None


def guest(args, d, kernel, phase, layout):
	if phase not in PHASES:
		raise ValueError("unknown rescue phase")
	readonly = phase not in ("interrupt", "restore")
	disk = d/"disk.raw"
	st = disk.lstat()
	if not stat.S_ISREG(st.st_mode) or st.st_nlink != 1 or st.st_size != 8 << 30:
		raise ValueError("expected the private disposable disk")
	drive = {"driver": "raw", "node-name": "trial", "read-only": readonly,
		"file": {"driver": "file", "filename": str(disk)}}
	(d/"trial-settings").write_text(phase+" "+layout+"\n")
	# Keep the secret out of the command line, the Maize image, and logs.
	with os.fdopen(os.memfd_create("interruption"), "w+b") as ram:
		with (d/"rescue.cpio").open("rb") as src:
			shutil.copyfileobj(src, ram)
		ram.flush()
		subprocess.run(["cpio", "--quiet", "-oL", "-H", "newc"], cwd=d,
			input=b"trial-init\ntrial-settings\nsecret\nawaken\nmaize\n", stdout=ram, check=True)
		ram.seek(0)
		cmd = [args.qemu, "-nodefaults", "-no-user-config", "-no-reboot", "-display", "none",
			"-serial", "stdio", "-monitor", "none", "-net", "none", "-m", "2048",
			"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
			"-machine", "pc", "-accel", "kvm" if args.kvm else "tcg", "-cpu", "host" if args.kvm else "max",
			"-kernel", kernel, "-initrd", f"/proc/self/fd/{ram.fileno()}",
			"-append", "console=ttyS0,115200 loglevel=3 rdinit=/trial-init reboot=k panic=1",
			"-blockdev", json.dumps(drive), "-device", "virtio-blk-pci,drive=trial"]
		if args.bios:
			cmd.extend(["-bios", args.bios])
		if args.rom_dir:
			cmd.extend(["-L", args.rom_dir])
		log = subprocess.check_output(cmd, pass_fds=(ram.fileno(),), stdin=subprocess.DEVNULL, timeout=300)
	if (d/"secret").read_bytes() in log:
		raise RuntimeError("guest echoed the disposable disk key")
	parse_console(log, phase)


def rehearse(args, d, kernel, bundle, system):
	layout = settings(system)
	subprocess.run([args.maize, "rescue", "--native", args.busybox, "--arise", args.arise,
		"--cryptsetup", args.cryptsetup, "--lvm", args.lvm, "--kernel-config",
		Path(bundle)/"boot"/("config-"+system["boot"]["release"]), "--output", d/"rescue.cpio"],
		check=True, stdout=subprocess.DEVNULL)
	for name in ("awaken", "maize"):
		shutil.copyfile(shutil.which(getattr(args, name)), d/name)
		(d/name).chmod(0o700)
	shutil.copyfile(Path(__file__).with_name("interrupted-guest.sh"), d/"trial-init")
	(d/"trial-init").chmod(0o700)
	for phase in PHASES:
		print("Maize rescue guest", phase, flush=True)
		guest(args, d, kernel, phase, layout)
	print("PASS interrupted install, boot mounts, EFI, initramfs, DHCP, and synthetic device firmware", flush=True)
