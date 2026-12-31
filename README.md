# Awaken

[Field guide](https://airencracken.github.io/awaken/) · [Linux amd64 downloads and checksums](https://github.com/airencracken/awaken/releases/tag/v0.0.1) · [Support on Ko-fi](https://ko-fi.com/airencracken)

**Bring Gentoo to life.** Awaken is a guided Gentoo installer in early
development. Review a mounted destination and optionally inspect a
stage3 installation archive or a stage4 backup without extracting it.
It works from a live system without Python,
Portage, or a running target.

A failed mount can leave a perfectly ordinary empty directory behind.
Extracting a stage there would put the files on the wrong filesystem.
Awaken compares the open directory with the kernel mount table and checks
for nested filesystems before you proceed.

## Plan a first boot

Start before partitioning. Choose an amd64 OpenRC system that can boot to
a console. The default uses Gentoo's prebuilt kernel. Choose
`--kernel custom` to plan a source build for the first boot. Add X after
you have a working login.

```sh
make build tui
bin/awaken first-boot
bin/awaken first-boot --fs btrfs --storage luks --loader grub-bios --json
bin/awaken-tui first-boot --tui --session x-no-elogind --kernel-config ./old.config
```

The defaults assume GPT, UEFI GRUB, a separate unencrypted ext4
`/boot`, an EFI System Partition at `/boot/efi`, and XFS on a linear
LVM volume inside LUKS2. Confirm the disk, firmware mode, and Secure
Boot policy separately. Awaken makes no device selection.

Press **s** for storage, **f** for filesystem, **b** for bootloader,
**c** to switch kernels, and **x** for the later session. Tab through the views and scroll with j/k.
Press q to print the selected plan for copying. Use `first-boot --help`
for the same choices on the command line.

1. Review package-specific USE settings against the target profile.
   Run the printed Arise previews inside the indexed target. They allow
   local binary packages with matching USE and source fallback.
2. Plan storage tools first. Review firmware and licenses separately.
   Mount the boot filesystems before installing the kernel.
   This baseline uses installkernel with dracut. Inspect the generated
   initramfs and boot entry before testing from a console.
3. After login, preview X separately. The no-elogind choice scopes its
   flags to Xorg. Check other consumers, input permissions, and graphics
   access before relying on the session.

With `--kernel-config`, supply a plain or gzip kernel config. Check early modules
in the initramfs and later modules in the installed system. Disabled user
namespaces prompt a workload review. Exit 1 signals a missing required
setting or inspection error. Exit 0 does not certify a boot. The planner
cannot check the storage controller, actual image contents, or firmware.

JSON uses `awaken.first-boot/v1`. Preview arguments are arrays in
`preview_argv`, `firmware_preview_argv`, `kernel_preview_argv`, and
optionally `later_preview_argv`. Awaken never runs those commands.

## Choose a kernel

Use `awaken first-boot --kernel binary` to preview
`sys-kernel/gentoo-kernel-bin` with an initramfs. Keep its working boot
entry if you decide to build a smaller kernel later. Use
`--kernel custom` to preview `sys-kernel/gentoo-sources` instead. Installing
sources alone leaves the system without a bootable kernel.

For a custom build, start with the **full** config from a known-good
kernel, including a distribution kernel if you have one. Check it against
the storage and bootloader you plan to use. To explicitly start from
the running kernel, pass `--kernel-config /proc/config.gz` if available.
On installer media this selects the installer's configuration.

```sh
awaken first-boot --kernel custom --kernel-config ./working.config --json
awaken first-boot --kernel custom --kernel-config ./working.config \
  --kernel-tree /usr/src/linux --fragment ./laptop.fragment --tui
```

In the Kernel tab, **w** opens the device monitor, **e** opens hardware
and package evidence, **i** reviews unobserved modules in custom mode,
and **v** offers a live Kconfig preview. Confirm only if you trust the
tree. Press **q** in Maize to return to your plan. These views require a
TUI-enabled Maize on PATH with support for the selected command.

The editor proposes built-in support for required boot options explicitly
disabled in the supplied config. It leaves unknown settings, modular
drivers, and user namespace policy for review. Without a config, the planner
leaves checks open and Maize discovers a local baseline. Press **p** in
the editor to see pending edits, **v** to inspect effects, and **w** to
save a new fragment when you supplied `--fragment`. No existing file is
replaced. Merge the fragment into your working config, resolve dependencies,
and rerun `first-boot --kernel-config` against the resulting full config.
Build and install the kernel, modules, and initramfs separately.

JSON includes `choices.kernel` and `kernel_tools` with argument arrays for
watch and review. Custom plans add `unobserved_argv` and `edit_argv`.
The planner prints these commands without executing them. Running
`edit_argv` separately executes kernel build tools and writes a fragment
if an output was requested. Append `--tui` to review before saving.

### Remember occasional hardware

```sh
awaken kernel watch --once --unbound
awaken kernel watch --json > devices.jsonl
awaken kernel --kernel-tree /usr/src/linux --unobserved --watch-log devices.jsonl --json
```

Connect peripherals during the second command, then press Ctrl+C. Keep the
full stream, including working devices. It contains device labels, IDs,
and timestamps. Provide `--watch-log devices.jsonl` to the first-boot TUI
to protect them during driver review. Use `--reference-modules DIR` with
watch or first-boot to consult a broader kernel's installed aliases.

Watch samples PCI functions and USB interfaces once per second. Short
connections can be missed. Unbound devices can be normal. Review trimming
candidates on the intended system after booting it. On installation media,
the running kernel, root, and installed packages describe the installer.

## Review kernel options

Install a version of Maize with `review --evidence` on your PATH. Use
a TUI-enabled Maize for the editor. Awaken delegates this optional command
to Maize and passes through its output, JSON schema, and exit status.

```sh
awaken kernel --kernel-tree /usr/src/linux --symbol bubblewrap
awaken kernel --kernel-tree /usr/src/linux --symbol nvme --json
awaken kernel --kernel-tree /usr/src/linux --live --tui --output ./laptop.fragment
```

Press `/` to find a device, driver, package, or symbol. Press `e` to
focus on matches and `a` for all options. Compare the running value with
a candidate supplied via `--config FILE`. Use `y`, `m`, or `n` to stage
changes, `v` to review their effects, `u` to undo, and `w` to write a new
fragment. For a script, try `--live --set USER_NS=y --json`.

Use `--live` only with trusted sources. It executes kernel build tools.
Driver matches are clues. Check coverage and warnings with `b`. On a
mounted `--root`, Maize skips the host's hardware and running settings.
Keep your working kernel until you have tested the new one.

## Check a target

Build on Linux with Go 1.26 or newer and Make. The default build is a
static CLI. The optional terminal interface uses Bubble Tea.

```sh
make build
bin/awaken plan --target /mnt/gentoo
bin/awaken plan --target /mnt/gentoo --json

make tui
bin/awaken-tui plan --target /mnt/gentoo --tui
```

Use an absolute path to an already mounted directory. You only need read
access. Use Tab or h/l to switch views, j/k to scroll, and q to leave.
To try a blocked plan without a spare disk, point Awaken at a normal
directory under your home directory.

Awaken refuses the running root and its aliases. It flags a missing mount,
existing files, nested mounts, a read-only filesystem, and zero available
space. Even a fresh filesystem can contain entries such as `lost+found`.
Inspect them before deciding what to do. Awaken never clears the directory.

## Check an archive

Verify the source and signature separately. Set `expected` to the trusted
SHA-512 digest of the archive you choose. XZ and Zstandard need trusted
`xz` and `zstd` programs in PATH. Plain tar, gzip, and bzip2 work out of the box.

```sh
bin/awaken plan --target /mnt/gentoo --stage3 stage3.tar.xz --sha512 "$expected"
bin/awaken-tui plan --target /mnt/gentoo --stage4 backup.tar.zst --sha512 "$expected" --tui
```

A mismatch stops inspection. Omitting the digest lets you inspect a trusted
archive and leaves the plan blocked. Review the saved profile, package
records, world selections, and any separate mounts. Allow extra space for
filesystem overhead and snapshots. The size estimate counts regular files.

## Read a result

The JSON schema identifier is `awaken.plan/v1`. A completed review includes
`read_only`, `blocked`, `target`, and `findings`. Each finding includes a
code, severity, and suggested next step. A mount ID and major/minor number
identify the current mount and device only for this session.

| Exit | Meaning |
| --- | --- |
| 0 | Review complete. Check that the device is the one you intended. |
| 1 | Blocked plan, or an inspection error on stderr. |
| 2 | Invalid command or arguments. |

There is no apply command. This preview cannot partition a disk, format a
filesystem, extract an archive, install a package, or edit a boot entry.
A clean review does not prove that a machine will boot.

## Where this is going

Rehearse the proposed layout and package installation in a disposable guest. Use [gentooling](https://github.com/airencracken/gentooling)
for shared checks, [Arise](https://airencracken.github.io/arise/) for packages
and recovery, and [Maize](https://github.com/airencracken/maize) for the
kernel, initramfs, and boot rehearsal.

Run `make check` for formatting, vet, and race tests in both builds.
Open [the site source](site/index.html) in a browser for example layouts.

## License

[GNU GPL version 3 only](LICENSE). The bundled Inter font uses the
[SIL Open Font License](site/Inter-LICENSE.txt).
