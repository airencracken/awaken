#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
"""Deploy a trusted Awaken NoCloud template on disposable local QEMU disks."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import select
import subprocess
import sys
import tempfile
import time


def template(path):
	if path.name not in ("gentoo.raw", "gentoo.qcow2") or not path.is_file() or path.is_symlink():
		raise ValueError("select a regular gentoo.raw or gentoo.qcow2 from a trusted build")
	with path.open("rb") as src:
		digest = hashlib.file_digest(src, "sha512").hexdigest()
	if digest+"  "+path.name not in (path.parent / "SHA512SUMS").read_text().splitlines():
		raise ValueError("template checksum differs from SHA512SUMS")
	fmt = path.suffix[1:]
	info = json.loads(subprocess.check_output(["qemu-img", "info", "--output=json", "-f", fmt, path]))
	if "backing-filename" in info or info["virtual-size"] != 4482 << 20:
		raise ValueError("expected an original standalone Awaken disk")
	return fmt


def forwarded_port(output):
	ports = re.findall(r"^\s*TCP\[HOST_FORWARD\]\s+\d+\s+127\.0\.0\.1\s+(\d+)\s+\S+\s+22\s", output, re.M)
	if len(ports) != 1 or not 0 < int(ports[0]) < 65536:
		raise RuntimeError("could not identify the guest's loopback SSH port")
	return ports[0]


def start(vm):
	# Ask QEMU for the port it bound. Avoid guessing a free port and racing
	# another rehearsal between closing a socket and launching QEMU.
	requests = [{"execute": "qmp_capabilities"},
		{"execute": "human-monitor-command", "arguments": {"command-line": "info usernet"}},
		{"execute": "cont"}]
	vm.stdin.write(b"".join(json.dumps(r).encode()+b"\n" for r in requests))
	vm.stdin.flush()
	replies = []
	data = b""
	end = time.monotonic() + 20
	while len(replies) < len(requests):
		if not select.select([vm.stdout], [], [], max(0, end-time.monotonic()))[0]:
			raise TimeoutError("QEMU monitor timed out")
		chunk = os.read(vm.stdout.fileno(), 8192)
		if not chunk:
			raise RuntimeError("QEMU exited before starting the guest")
		data += chunk
		while b"\n" in data:
			line, data = data.split(b"\n", 1)
			msg = json.loads(line)
			if "error" in msg:
				raise RuntimeError(msg["error"])
			if "return" in msg:
				replies.append(msg["return"])
	return forwarded_port(replies[1])


def ssh(port, user, key, known, command):
	return subprocess.run(["ssh", "-F", "/dev/null", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "HostKeyAlias=awaken-test", "-o", "HashKnownHosts=no", "-o", "UpdateHostKeys=no",
		"-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "UserKnownHostsFile="+str(known),
		"-o", "StrictHostKeyChecking="+("yes" if known.exists() else "accept-new"),
		"-i", key, "-p", port, user+"@127.0.0.1", command],
		env=dict(os.environ, LC_ALL="C"), timeout=20, capture_output=True, text=True)


CHECK = """test -e /var/lib/awaken-cloud/instance.json &&
test ! -e /etc/local.d/awaken.start && test ! -e /awaken-lab &&
hostname && id -un && findmnt -nro FSTYPE,FSROOT / &&
cat /sys/block/vda/vda3/size && stat -f -c '%b %S' / && sync"""


def verify(report, args, hostname):
	host, user, mount, sectors, stats = report.splitlines()
	blocks, size = map(int, stats.split())
	expected = (6144 - 385 - 1 if args.grow_root else 4096) * 2048
	if (host, user, mount) != (hostname, args.user, args.fs+" /"+args.subvol):
		raise RuntimeError(f"unexpected guest identity or root mount {report!r}")
	if int(sectors) != expected or not expected*512*0.9 < blocks*size <= expected*512:
		raise RuntimeError(f"unexpected partition or filesystem size {report!r}")
	return {"hostname": host, "user": user, "mount": mount, "sectors": expected, "filesystem_bytes": blocks*size}


def boot(args, disk, seed, key, denied):
	known = disk.with_suffix(".known")
	serial = disk.with_suffix(".serial")
	cmd = [args.qemu, "-nodefaults", "-no-user-config", "-no-reboot", "-S", "-qmp", "stdio",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-display", "none", "-serial", "file:"+str(serial), "-monitor", "none",
		"-accel", "kvm" if args.kvm else "tcg", "-cpu", "host" if args.kvm else "max",
		"-m", "1024", "-machine", "pc,hpet=off", "-bios", args.firmware, "-boot", "order=c,strict=on",
		"-drive", f"file={disk},if=virtio,format=qcow2",
		"-netdev", "user,id=nic,restrict=on,hostfwd=tcp:127.0.0.1:0-:22",
		"-device", "virtio-net-pci,netdev=nic,romfile="]
	if args.rom_dir:
		cmd += ["-L", args.rom_dir]
	if seed:
		cmd += ["-drive", f"file={seed},if=none,id=seed,readonly=on,format=raw",
			"-device", "virtio-blk-pci,drive=seed,addr=0x10"]
	with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as vm:
		try:
			port = start(vm)
			end = time.monotonic() + 180
			error = "guest did not complete startup"
			while vm.poll() is None and time.monotonic() < end:
				time.sleep(1)
				if not serial.exists() or b"Starting local" not in serial.read_bytes():
					continue
				if key is None:
					log = serial.read_bytes()
					if b"awaken first boot" not in log or b"Starting sshd" in log:
						raise RuntimeError("absent or invalid seed did not block SSH at startup")
					if seed and b"conflicting FAT labels" not in log:
						raise RuntimeError("failed before checking the damaged seed label")
					probe = ssh(port, args.user, denied, known, "true")
					if probe.returncode != 255 or known.exists() or vm.poll() is not None:
						raise RuntimeError("expected a running guest with SSH unavailable")
					return
				result = ssh(port, args.user, key, known, CHECK)
				if result.returncode == 255:
					error = result.stderr
					continue
				result.check_returncode()
				report = verify(result.stdout, args, key.name)
				wrong = ssh(port, args.user, denied, known, "true")
				if wrong.returncode != 255 or "Permission denied" not in wrong.stderr:
					raise RuntimeError("could not confirm rejection of the other instance's SSH key")
				return report
			raise RuntimeError(error)
		except Exception:
			if serial.exists():
				print(serial.read_bytes()[-1800:].decode(errors="replace"), file=sys.stderr)
			raise
		finally:
			if vm.poll() is None:
				try:
					vm.communicate(b'{"execute":"quit"}\n', timeout=10)
				except (BrokenPipeError, subprocess.TimeoutExpired):
					vm.kill()


def host_key(disk):
	fields = disk.with_suffix(".known").read_text().split()
	if len(fields) != 3 or fields[:2] != ["awaken-test", "ssh-ed25519"]:
		raise RuntimeError("expected one recorded SSH host key")
	return fields[2]


def conflicting_label(data):
	"""Change only the FAT16 boot label. Keep the directory and login key intact."""
	if data[43:54] != b"CIDATA     " or data[54:62] != b"FAT16   ":
		raise ValueError("expected an Awaken FAT16 seed")
	return data[:43] + b"WRONG      " + data[54:]


def rehearse(args, d):
	fmt = template(args.disk)
	def run(*cmd):
		subprocess.run(cmd, check=True, stdout=subprocess.DEVNULL)

	def overlay(name):
		disk = d / (name+".qcow2")
		run("qemu-img", "create", "-f", "qcow2", "-F", fmt, "-b", args.disk.absolute(), disk, "6G")
		return disk

	keys = [d / name for name in ("kestrel", "merlin")]
	seeds = [k.with_suffix(".img") for k in keys]
	for key, seed in zip(keys, seeds):
		run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
		run(args.awaken.absolute(), "cloud", "seed", "--instance-id", "vm-"+key.name, "--hostname", key.name,
			"--authorized-key", key.with_suffix(".pub"), "--output", seed, "--apply")
	damaged = d / "conflicting.img"
	damaged.write_bytes(conflicting_label(seeds[0].read_bytes()))
	disk = overlay("first")
	clone = overlay("second")
	results = []
	for name, volume, seed, key, denied in [
		("Missing seed", overlay("empty"), None, None, keys[0]),
		("Conflicting label", overlay("damaged"), damaged, None, keys[0]),
		("Initial login", disk, seeds[0], keys[0], keys[1]),
		("Replacement seed", disk, seeds[1], keys[0], keys[1]),
		("Detached seed", disk, None, keys[0], keys[1]),
		("Independent clone", clone, seeds[1], keys[1], keys[0]),
	]:
		result = boot(args, volume, seed, key, denied)
		results.append({"check": name, "guest": result})
		if not args.json:
			detail = "SSH stayed disabled" if not result else f"{result['user']}@{result['hostname']}  {result['mount']}  {result['filesystem_bytes']:,} bytes"
			print(f"{name} passed  |  {detail}", flush=True)
	if host_key(disk) == host_key(clone):
		raise RuntimeError("two guests share an SSH host key")
	if args.json:
		print(json.dumps({"boots": results, "distinct_host_keys": True}))


def main():
	parser = argparse.ArgumentParser(description=__doc__)
	parser.add_argument("--disk", required=True, type=Path)
	parser.add_argument("--awaken", required=True, type=Path)
	parser.add_argument("--firmware", required=True, type=Path)
	parser.add_argument("--user", required=True)
	parser.add_argument("--fs", required=True, choices=("ext4", "xfs", "btrfs"))
	parser.add_argument("--subvol", default="")
	parser.add_argument("--grow-root", action="store_true", help="expect expansion to fill a 6 GiB disk")
	parser.add_argument("--qemu", default="qemu-system-x86_64")
	parser.add_argument("--rom-dir", type=Path)
	parser.add_argument("--kvm", action="store_true")
	parser.add_argument("--json", action="store_true")
	args = parser.parse_args()
	if not re.fullmatch(r"[a-z_][a-z0-9_-]{0,30}", args.user) or args.user == "root":
		parser.error("use the non-root template login")
	if args.subvol and args.fs != "btrfs":
		parser.error("--subvol requires Btrfs")
	try:
		with tempfile.TemporaryDirectory(prefix="awaken-cloud-") as tmp:
			if "," in tmp or "\n" in tmp:
				parser.error("choose a TMPDIR without commas or newlines")
			rehearse(args, Path(tmp))
	except (ValueError, RuntimeError, OSError, subprocess.SubprocessError) as error:
		parser.error(str(error))


if __name__ == "__main__":
	main()
