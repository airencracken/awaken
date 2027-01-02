# Awaken

[Field guide](https://airencracken.github.io/awaken/) · [Linux amd64 downloads and checksums](https://github.com/airencracken/awaken/releases/tag/v0.1.0) · [Support on Ko-fi](https://ko-fi.com/airencracken)

**Bring Gentoo to life.** Awaken is a guided Gentoo installer in early
development. Review a mounted destination and optionally inspect a
stage3 installation archive or a stage4 backup without extracting it.
It works from a live system without Python,
Portage, or a running target.

A failed mount can leave a perfectly ordinary empty directory behind.
Extracting a stage there would put the files on the wrong filesystem.
Awaken compares the open directory with the kernel mount table and checks
for nested filesystems before you proceed.

## Pick up an interrupted installation

From the live environment, mount the target as you normally would.
These read-only checks also work on a Handbook installation.

```sh
awaken resume --target /mnt/gentoo
awaken doctor --target /mnt/gentoo --json
awaken doctor --target /mnt/gentoo --running --module-release 6.12.1-gentoo
```

Start with the first blocker. If a separate boot volume is missing,
confirm its identity and mount it before copying anything. Rerun the check
after each repair. Resume also checks profile, repository, and chroot
mounts. Doctor checks the installation before reboot. Neither command
executes target programs, writes files, or continues an installation.

A single literal GRUB, Extlinux, or loader entry can reveal a missing image
or a stale root UUID. Check alternative entries, firmware selection, encrypted
storage, subvolumes, and login access yourself. A review item means some
evidence is missing or ambiguous. Exit 0 can still include reviews.
Exit 1 indicates a blocker or inspection error. Exit 2 indicates bad arguments.

Use `--running` only on the destination machine. Select a release explicitly
when several module trees exist. Use `--tui` instead of `--json` to browse.
## Start a guided installation

Build a [Gentoo LiveGUI USB image with the Awaken toolkit](scripts/livegui.md)
for a live hardware check and an optional offline stage3.

On amd64 live media, run `awaken guide` before you partition. It asks about
the machine, storage, kernel, init system, networking, and first login. Each step links
to the relevant [Gentoo Handbook](https://wiki.gentoo.org/wiki/Handbook:AMD64)
chapter. Start with a console and the binary kernel if you want to get to
a working login before customizing X or building your own kernel.

Build from this checkout and pick either interface.

```sh
make build tui
bin/awaken guide --save ./laptop.json
# Or use the full-screen interview
bin/awaken-tui guide --tui --save ./laptop.json
```

Enter accepts a default. In the text interview, use `:back` and `:quit`.
In the TUI, use j/k or arrows, Left to go back, and Esc to cancel.
Confirming generates a plan. Only `--save` writes a file. Choose a new
path outside the target. Keep a copy somewhere persistent if you reboot.

```sh
bin/awaken guide --profile ./laptop.json
bin/awaken guide --profile ./laptop.json --edit --save ./revised.json
bin/awaken guide --profile ./laptop.json --json
```

The saved `awaken.machine/v1` profile contains your choices. Disk names,
credentials, root SSH access, partition growth, and permission to write
stay separate. Use `--batch` for a scripted plan. `--json` skips questions
and returns an `awaken.guide/v1` report with checks and preview arguments.
Add `--kernel-config FILE` to check an existing kernel configuration.

1. Identify the disk, prepare storage yourself, and mount only the empty
   root. Verify the stage3 signature and obtain its trusted SHA-512.
   Check the mount, filesystem, subvolume, and archive before extraction.

   ```sh
   bin/awaken guide --profile ./laptop.json --target /mnt/gentoo \
     --stage3 ./stage3.tar.xz --sha512 "$expected"
   ```

2. Resolve any blockers. Extract the matching stage3 yourself, mount the
   boot filesystems, prepare the chroot, and review the package previews.
   Install the packages and stage the matching kernel bundle using the
   plan. Replace placeholders with your own paths and device identifiers.
3. For GRUB UEFI, preview the final configuration from live media. This
   example assumes a console login and a bundle staged in `./boot-bundle`.

   ```sh
   bin/awaken install --profile ./laptop.json --target /mnt/gentoo --from ./boot-bundle
   ```

   For SSH or console plus SSH, also pass `--authorized-key ./login.pub`.
   Check mounts, login access, and the boot entry before repeating with
   `--apply`. Console passwords require a terminal. GRUB BIOS and
   Extlinux need manual setup.

### Inspect disks before choosing one

```sh
bin/awaken disks
bin/awaken-tui disks --tui
bin/awaken disks --disk /dev/nvme0n1 --probe --json
bin/awaken-tui disks --disk /dev/nvme0n1 --probe --tui
```

Follow the disk through its partitions, LUKS mappings, and logical volumes
to see which filesystems and swap devices are in use. Press j/k to switch
disks, PgUp/PgDn to scroll, r to rescan after hotplug, and q to leave.
The JSON report (`awaken.disks/v1`) includes byte sizes, partition starts,
parent and child device numbers, and reasons for blocking a whole-disk plan.

By default, `disks` reads kernel metadata and optional cached udev types.
Add `--probe` with one whole disk to read up to 68 KiB at the start and
4 KiB at the end of that disk and each direct partition. This needs read
access to the devices. It skips mapped volumes. JSON `samples` entries
use major:minor keys and omit UUIDs. The probe recognizes GPT, MBR,
LUKS, LVM2, swap, XFS, Btrfs, FAT, and the shared ext2/3/4 signature.

On a disk with a partition signature, `--probe` also reads the partition
metadata. Inspect an offline raw image without a loop device or root access.

```sh
bin/awaken disks --image ./disk.raw
bin/awaken disks --image ./4kn.raw --sector-size 4096 --json
bin/awaken-tui disks --image ./disk.raw --tui
```

The image sector size defaults to 512 bytes. In the table, use **j/k** to
select a partition or gap, **g/G** to jump to either end, and **u** to
switch sizes between human units and sectors. On a live device, **p**
switches between the partition table and the device tree with mounts.

JSON `partition_table` ranges use inclusive sector numbers. Gaps exclude
GPT metadata and MBR extended containers. **Gaps can hold boot code or
other data.** A type code alone cannot identify a filesystem. Awaken
checks both GPT copies (up to 4 MiB per entry array) or follows up to
256 extended boot records. It refuses hybrid, overlapping, or inconsistent
tables. It never repairs a table during inspection.

For a new disk, run `bin/awaken guide --disk /dev/vdb` using its exact
path. Partitions, mappings, signatures, mounts, active swap, zero capacity,
or read-only media stop the plan. Otherwise the guide samples the disk
read-only and refuses to save a profile if it finds any nonzero data or
cannot complete the read. Use `--disk-size` for a hypothetical layout or
`--target` to check an empty root you already prepared.

**Zero samples can miss existing data.** Cached types can be stale. Only
mounts visible to the current process can be reported. Verify the physical
device, its contents, and your backups independently.

### Draft a partition table

Try a blank disk or start with a guide layout. These previews need no
root access. The first command opens an editor. The second shrinks the
draft data partition to 4 GiB and uses the remaining space for swap.

```sh
bin/awaken-tui partition --disk-size 512GB --loader grub-efi --tui
bin/awaken partition --disk-size 8GiB --table mbr --loader extlinux \
  --storage plain --edit resize:2:4GiB --edit add:swap:rest --json
```

| Key | Action |
| --- | --- |
| j/k, g/G | Select a partition or gap, or jump to the first or last row |
| n | Create in a gap. Enter `512MiB`, `2GiB@4GiB` for an explicit start, or leave blank to fill |
| r, t | Resize from the same start, or change type with the arrow keys |
| b, d | Toggle the boot flag, or delete after confirmation |
| u, Ctrl+r | Undo or redo |
| s, Enter, q | Toggle units, finish the draft, or cancel |

The bar gives small partitions a visible marker. Use the sector columns
for exact boundaries. The editor reserves at least 1 MiB at each end and
shows only usable gaps. JSON includes the raw table gaps and a
`preview_argv` array that reproduces the draft without writing. In the
editor, finish to print the equivalent command.

To create a new sparse file, add `--output`. CLI mode creates it immediately
after validation. In the TUI press **w** to review and **y** to confirm.
Choose a trusted directory that supports hard links. An existing destination
is refused, including a symlink. An example with a blank GPT follows.

```sh
bin/awaken partition --disk-size 8GiB --edit add:efi:512MiB \
  --edit add:linux:rest --output ./trial.raw
bin/awaken disks --image ./trial.raw
```

Use `--sector-size 4096` on both commands for 4 KiB sectors. New images
support 128 GPT slots or four primary MBR partitions. The writer reads
back and verifies both the draft and its partition boundaries before
publishing. **The image contains only partition metadata.** No boot code,
filesystem, encryption, or volume group is created. Edits can invalidate a
template's boot requirements. The editor never resizes existing data.

### Provision a new storage image

Use `awaken provision` to rehearse storage before touching a real disk.
By default, this creates empty root and boot filesystems. To include
Gentoo, see [Build a Gentoo system image](#build-a-gentoo-system-image).

```sh
bin/awaken provision --disk-size 16GiB --storage luks-lvm \
  --lv kestrel/root --root-size 8GiB --fs xfs
bin/awaken-tui provision --tui --disk-size 16GiB --profile ./kestrel.json
bin/awaken provision --disk-size 8GiB --table mbr --loader grub-bios \
  --storage plain --fs btrfs --subvol @/root --json
```

Preview works without root, QEMU, or a passphrase. With `--profile`, use
the machine profile saved by `awaken guide`. Supply sizes separately.
The profile controls storage, filesystem, subvolume, and boot layout.
The same `--edit` operations as `partition` are available, but only the
end of the final data partition may differ from the template. For example,
`--edit resize:3:10GiB` leaves room at the end of a 16 GiB UEFI disk.
Use `--root-size` to leave free space inside a volume group.

To create an image, run on a Linux amd64 host with a trusted directory
that supports sparse files and hard links. This example uses an encrypted
linear LV with an XFS filesystem.

```sh
bin/awaken provision --disk-size 16GiB --storage luks-lvm \
  --lv kestrel/root --root-size 8GiB --fs xfs \
  --kernel ./linux --busybox ./busybox --cryptsetup ./cryptsetup --lvm ./lvm \
  --output ./kestrel.raw --kvm --apply
```

- Use trusted QEMU, guest binaries, and firmware. The kernel must have
  serial console, initramfs, devtmpfs, virtio PCI and block, the partition
  parser, and the selected filesystem and storage drivers built in.
  Include ext4 for `/boot` and VFAT for UEFI. Use `--bios` and `--rom-dir`
  for a custom QEMU firmware installation. Omit `--kvm` for emulation.
- Put `mke2fs` in PATH, plus `mkfs.fat` for UEFI and `mkfs.xfs` or
  `mkfs.btrfs` for those root filesystems. Use a full static BusyBox.
  Prefer static cryptsetup, LVM, and Btrfs tools. Use `--btrfs FILE`
  for subvolume creation. Awaken bundles linked libraries from standard
  amd64 directories. Plugins and custom loader paths are outside this check.
- For LUKS2, enter the new passphrase twice. For automation, use
  `--key-file FILE` with a private 0400 or 0600 regular file. All 1 to
  4096 bytes count, including a trailing newline. Keep the key separately.
  The guest receives it in a sealed in-memory initramfs. The host, QEMU,
  guest kernel, and bundled tools must all be trusted.
- The first guest checks disk geometry, creates the requested layers,
  mounts root, tests a write, and closes the mappings. A fresh guest
  reopens the image read-only and checks the mounts. Awaken checks the
  outer signatures and partition table before publishing. No network,
  host loop devices, or host volume activation is needed.
- With `--tui --apply`, press **y** to confirm or **q** to cancel.
  JSON reports use `awaken.provision/v1`. Check `verified` before consuming
  the output. An existing destination is always refused.

To repeat the storage matrix, run the following with `sfdisk` (including
`--sector-size` support) and `blkid` available. It runs 12 combinations
of ext4, XFS, and Btrfs with plain, LVM, LUKS2, and LUKS2 plus LVM storage.
The cases vary sector size and partition table. Temporary images and
test keys are discarded.

```sh
python3 scripts/rehearse-provision.py --awaken bin/awaken --kernel ./linux \
  --busybox ./busybox --cryptsetup ./cryptsetup --lvm ./lvm --btrfs ./btrfs --kvm
```

### Build a Gentoo system image

This example targets an amd64 UEFI guest with a plain XFS root, wired
DHCP, and SSH. Use a trusted stage3 and verify the signature on the
digest file separately. Set `expected` to its SHA-512 for that archive.
Use `--init openrc` with an OpenRC stage3 or `--init systemd` with a
systemd stage3. Profiles created before this option default to OpenRC.

```sh
bin/awaken guide --batch --hostname kestrel --user alex --login ssh \
  --init systemd --storage plain --fs xfs --kernel custom --initramfs maize \
  --disk-size 8GiB --save ./guest.json

uuid=$(cat /proc/sys/kernel/random/uuid) || exit 1
bin/awaken kernel stage --kernel-tree /usr/src/linux --config ./guest.config \
  --busybox ./busybox --fs xfs --device "UUID=$uuid" --serial \
  --require-built-in VIRTIO_NET --require-built-in VIRTIO_PCI \
  --output ./guest-boot --apply || exit 1

bin/awaken provision --profile ./guest.json --disk-size 8GiB \
  --stage3 ./stage3.tar.xz --sha512 "$expected" --bundle ./guest-boot \
  --authorized-key ./login.pub --output ./guest.raw \
  --kernel ./installer-linux --busybox ./busybox --kvm
```

The last command previews the installation. Review the hostname, user,
key fingerprint, storage, and package requests. Repeat with `--apply`
to create the image. Use `--json` for the `system` object or run the TUI
build with `--tui`. Supply one Ed25519 public key. The account joins
wheel. **Plan administrator access separately.** Only `--allow-root-key`
authorizes the same key for root.

- `--kernel` runs the installer guests. The staged bundle supplies the
  kernel for the installed OS. Check the target network driver. The
  installer needs the storage tools above, XZ Utils, and GNU tar with
  ACL and extended attribute support in PATH. Awaken brings the tools
  into the guest, restores numeric owners, permissions, ACLs, and all
  xattr namespaces, and stops on extraction warnings. Only use a trusted
  stage3. Enable ACL support for your root filesystem in both kernels.
- Generate a new UUID per disk. For Maize with LUKS, give the bundle the
  outer UUID. For dracut or genkernel, use a filesystem UUID and a
  separate `--luks-uuid` when encrypted. For unencrypted LVM use dracut
  or genkernel. The automated image path requires GPT and GRUB UEFI.
- To add packages, append `--arise ./arise --repository ./gentoo
  --binpkgs ./binpkgs --package app-arch/lz4`. Repeat `--package` for
  each unversioned category/name. Use a trusted static Arise, a local
  repository with the profile and dependencies, and compatible binary
  packages. Choose an output path outside the bundle, repository,
  and package cache. Combined installation inputs must fit in 4 GiB.
- The first VM checks the archive, extracts it, runs Arise's binary-only
  preview and approved plan when requested, and finishes the installation.
  The offline repository, package cache, temporary Arise binary, and
  rollback store stay outside the installed system. The second VM checks
  mounts, boot files, SSH configuration, requested packages, and world
  entries on the read-only disk. A failed check prevents publication.

**Test the actual boot separately.** `verified` covers installation checks.
To repeat the firmware test, run `python3 scripts/rehearse-system.py
--awaken bin/awaken --firmware ./OVMF.fd` with the same profile, stage3,
digest, bundle, installer kernel, BusyBox, and optional package and guest
tool flags. The script supplies its own temporary keys and 8 GiB image.
Use a serial boot bundle with virtio networking. It boots a disposable
snapshot, connects over loopback SSH, checks PID 1 and the mounts, and
requires rejection of a second key and root login.

### Rehearse an encrypted installation from source

Run two independent installations using a trusted clean amd64 source
tree, a complete kernel config, static helpers, and a matching stage3.
The example uses the OpenRC stage3 whose signed digest you verified.
It needs Maize and GRUB tools on PATH. Change the init selection and
archive together to rehearse systemd.

```sh
bin/awaken guide --batch --hostname kestrel --user alex --login ssh \
  --init openrc --storage luks-lvm --lv kestrel/root --fs xfs \
  --kernel custom --initramfs maize --disk-size 8GiB --save ./trial.json || exit 1
python3 scripts/rehearse-system.py --awaken bin/awaken --profile ./trial.json \
  --kernel-tree /usr/src/linux --config ./guest.config --jobs 8 \
  --busybox ./busybox --cryptsetup ./cryptsetup --lvm ./lvm \
  --stage3 ./stage3.tar.xz --sha512 "$expected" --firmware ./OVMF.fd \
  --arise ./arise --repository ./gentoo --binpkgs ./binpkgs \
  --package app-arch/lz4 --package dev-libs/snowball-stemmer --kvm --repeat 2
```

Each run builds a new kernel, Maize initramfs, and GRUB EFI loader.
It uses a fresh UUID, passphrase, SSH keys, and disposable disk. The
new kernel runs the installer and the installed system. Include built-in
virtio PCI, block, and network drivers, a serial console, GPT, ext4,
VFAT, XFS with POSIX ACLs, and device mapper with dm-crypt. Pass a
separate installer kernel with `--kernel` if necessary. After SSH login,
the script checks the running kernel release against the staged manifest.
The script removes its temporary files after each run, including failures.

The KVM rehearsal passed on XFS with a custom 7.3.0-gentoo kernel and
a Maize initramfs in the following configurations.

| amd64 stage3 | Storage | Offline package check |
| --- | --- | --- |
| OpenRC 20260906T170102Z | LVM inside LUKS2 | Installed lz4 and snowball-stemmer |
| systemd 20261231T001550Z | Plain GPT partition or LVM inside LUKS2 | Reinstalled lz4 and installed snowball-stemmer |

Two clean kernel builds booted encrypted OpenRC installations. One
initial SSH check timed out. Four subsequent snapshot boots of that
disk passed. The harness now waits briefly at the LUKS prompt before
sending input. A separate OpenRC fixture retained a named ACL, a default
directory ACL, a user xattr, a hard link, mode, and numeric ownership
after boot. These checks cover virtual hardware and wired networking.

### Rehearse recovery before the first boot

Add `--interrupt --maize ./maize` to the command above. Use static
Awaken, Maize, Arise, BusyBox, cryptsetup, and LVM binaries, GNU cpio
on the host, and a GRUB UEFI profile with DHCP and XFS on LVM inside
LUKS2. Keep `--arise ./arise` even if you omit the repository, binary
packages, and package requests. To reuse a staged boot tree for one
run, replace the kernel build and repeat options with
`--bundle ./bundle --kernel ./bundle/boot/awaken-*/linux`.
Check that the installer kernel also has `CONFIG_XFS_POSIX_ACL=y`
if stage3 extraction fails.

The script provisions its own 8 GiB image. Four separate Maize rescue
guests unlock it without networking.

1. Withhold the initramfs, the fallback EFI loader, and the DHCP service link.
2. Attach the disk read-only. Check that `awaken resume` catches the
   unmounted boot partition. Mount both boot volumes and check the
   remaining faults with Awaken, `arise doctor network`, and `maize compare`.
3. Restore only the files the test moved. Confirm that Maize sees a
   temporarily supplied firmware file and remove the fixture.
4. Reopen the disk read-only and verify the repaired state. Boot the
   installed system through UEFI and run the SSH checks above.

Both encrypted configurations in the table passed this exercise under
KVM. This simulates an incomplete installation after provisioning.
It does not test a sudden power loss. VirtIO needs no external firmware,
so the test adds a synthetic declaration in RAM. Real device firmware
loading and recovery on physical hardware remain untested.

### Plan an encrypted laptop

Try a layout before picking a real disk. The example assumes an empty
512 GB disk, a separate EFI partition and ext4 /boot, and one LUKS2
container. Inside it, the volume group `kestrel` holds the XFS root LV.

```sh
bin/awaken-tui guide --tui --disk-size 512GB
# Or preview the same layout without prompts
bin/awaken guide --batch --hostname kestrel --user alex --storage luks-lvm \
  --lv kestrel/root --fs xfs --disk-size 512GB --root-size 128GiB \
  --save ./kestrel.json
bin/awaken guide --profile ./kestrel.json --disk-size 1TB --json
```

The guide estimates partition offsets, mapping overhead, root size, and
free space for snapshots or growth. `auto` aims to leave 15% of the group
free. The estimate assumes a 4 GiB minimum root and 4 MiB extents. Check
actual free extents with `vgs`. These sizes apply to the current preview.
The profile remembers the volume name so you can try other capacities.

After preparing storage manually, unlock LUKS, activate the volume group,
and mount only the empty root LV. Run the check before extracting anything.

```sh
bin/awaken guide --profile ./kestrel.json --target /mnt/gentoo
```

Awaken checks the active layers from the mounted root down to the backing
device. It checks the LV name and distinguishes the outer LUKS UUID from
the inner filesystem UUID. The kernel preview uses identifiers it could
resolve. Review any remaining placeholders. This check cannot establish
that your passphrase, recovery media, or boot firmware work.

## Plan a first boot

Start before partitioning. Choose an amd64 OpenRC or systemd system that can boot to
a console. The default uses Gentoo's prebuilt kernel. Choose
`--kernel custom` to plan a source build for the first boot. Add X after
you have a working login.

```sh
make build tui
bin/awaken first-boot
bin/awaken first-boot --init systemd --kernel-config ./guest.config
bin/awaken first-boot --fs btrfs --storage luks --loader grub-bios --json
bin/awaken-tui first-boot --tui --session x-no-elogind --kernel-config ./old.config
```

The defaults assume GPT, UEFI GRUB, a separate unencrypted ext4
`/boot`, an EFI System Partition at `/boot/efi`, and XFS on a linear
LVM volume inside LUKS2. Confirm the disk, firmware mode, and Secure
Boot policy separately. Awaken makes no device selection.

Press **s** for storage, **f** for filesystem, **b** for bootloader,
**t** for the partition table on BIOS, **c** to switch kernels, **d** to cycle through Maize, dracut, and genkernel for a
custom kernel, and **x** for the later session. Tab through the views and scroll with j/k.
Press q to print the selected plan for copying. Use `first-boot --help`
for the same choices on the command line.

1. Review package-specific USE settings against the target profile.
   Run the printed Arise previews inside the indexed target. They allow
   local binary packages with matching USE and source fallback.
2. Plan storage tools first. Review firmware and licenses separately.
   Mount the boot filesystems before installing the kernel.
   The binary kernel uses installkernel with dracut. Inspect the generated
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
optionally `later_preview_argv`. For GRUB UEFI, `kernel_tools` includes
`guided_install_template_argv` for a fresh stage and `install_template_argv`
for boot files alone. Choose one. The planner never runs those commands.

### Plan legacy BIOS

```sh
bin/awaken guide --batch --hostname tower --user alex --disk-size 256GiB \
  --loader grub-bios --table mbr --storage plain --fs ext4
bin/awaken first-boot --loader extlinux --table gpt --kernel-config ./old.config
```

| BIOS loader | MBR | GPT |
| --- | --- | --- |
| GRUB | First partition starts at 1 MiB to leave room for the core image | Separate 2 MiB unformatted BIOS boot partition |
| Extlinux | Active primary `/boot` and `mbr.bin` | Legacy BIOS bootable flag on `/boot` and `gptmbr.bin` |

The guide saves the table choice in your profile. Older profiles use GPT.
MBR plans stop at 2 TiB assuming 512-byte sectors. Review the kernel check
for `CONFIG_MSDOS_PARTITION` or `CONFIG_EFI_PARTITION`. Legacy bootloader
installation is manual. Awaken's automated installer requires UEFI GRUB
and GPT.

## Finish a fresh installation

After verifying and extracting a trusted amd64 OpenRC or systemd stage3, mount
the separate ext4 boot partition at `/boot` and the FAT EFI partition at
`/boot/efi` under the new root. Use a staged GRUB UEFI bundle matching
the root device, encryption, LVM, and subvolume. Run from trusted live
media with procfs, sysfs, and readable block nodes in `/dev`. Awaken reads
the selected devices directly to verify IDs and generate fstab. No udev
database or UUID links are required for these checks. Unlock encrypted
devices and activate logical volumes before mounting them.

For a laptop with a local console, preview the changes first.

```sh
awaken install --target /mnt/gentoo --from ./boot-bundle \
  --hostname kestrel --user alex --network dhcp --console-passwords
```

Add `--json` for `awaken.install/v1` or `--tui` to review interactively.
Check the selected devices and UUIDs, then repeat with `--apply`. The
terminal build asks for confirmation in the review. With
`--console-passwords`, the target's `passwd` prompts for local user and
root passwords. Keep the terminal attached and make the target's virtual
filesystems available for PAM. Use `--network offline` to leave DHCP off.

For a remote login, use `--network dhcp --authorized-key ./login.pub`.
Supply a single Ed25519 public key. OpenRC uses dhcpcd. Select
`--init systemd` for a matching stage3 to use networkd and resolved.
The systemd installer leaves an empty `/etc/machine-id` for first boot
and refuses existing network files or resolver configuration. Use a
console session for systemd and set up the desktop after first login.
The NoCloud service and stage4 export rehearsal currently require OpenRC.

Both paths configure key-only SSH. The report shows the key fingerprint. Root SSH stays off
unless you add `--allow-root-key`, which grants the same key root access.
A wheel account alone cannot administer the system. Plan a local root
password or an explicit administrative access path.

Apply runs programs from the target as root. Only use a trusted fresh
stage3. The installer refuses active fstab entries, existing login homes,
and unexpected mounts over configuration or home directories. It keeps
the old file as `/etc/fstab.awaken-original`. Account changes and service
configuration can persist if a later step fails. Inspect those changes
and preview `awaken kernel install` before rebooting. The command does
not partition a disk, create LUKS keys, or extract an archive.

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
disabled in the supplied config. With Maize it also proposes building in
early drivers that are currently modules. With dracut or genkernel, check those modules
in the generated image. Review unknown settings and user namespace policy separately. Without a config, the planner
leaves checks open and Maize discovers a local baseline. Press **p** in
the editor to see pending edits, **v** to inspect effects, and **w** to
save a new fragment when you supplied `--fragment`. No existing file is
replaced. Pass the new fragment and the original config to `kernel stage`.
Check the resulting `boot/config-RELEASE` before installation.

JSON includes `choices.kernel`, `choices.initramfs`, and `kernel_tools` with argument arrays for
watch and review. Custom plans add `unobserved_argv` and `edit_argv`.
The planner prints these commands without executing them. Running
`edit_argv` separately executes kernel build tools and writes a fragment
if an output was requested. Append `--tui` to review before saving.

### Stage a bootable kernel

For amd64 GRUB UEFI, `first-boot` prints two command templates. JSON puts
them in `kernel_tools.stage_template_argv` and `install_template_argv`.
Substitute the actual paths, release, and UUIDs. Both commands preview by
default. Add `--apply` to each command individually to write. Use `--json`
for automation or `--tui` to review and confirm with **y**.

Run staging as an unprivileged user with trusted inputs and tools. Both
routes need `grub-mkstandalone` and its x86_64-efi modules. Use a new output
directory outside the target. The preview checks options. The build checks
the inputs and runs the tools.

**Distribution kernel.** After installing gentoo-kernel-bin in the target,
use the exact release suffix from its files and the UUID of the filesystem
that will mount at `/`. The example assumes a plain XFS root.

```sh
awaken kernel stage --binary-root /mnt/gentoo --release "$release" \
  --fs xfs --device "UUID=$root_uuid" --output ./dist-boot
```

This copies `boot/vmlinuz-RELEASE`, `boot/config-RELEASE`,
`boot/initramfs-RELEASE.img`, and `lib/modules/RELEASE`. Inspect the supplied
dracut image for drivers, firmware, and unlock tools. For LUKS add
`--luks-uuid "$luks_uuid"`. For LVM add `--lv vg0/root`.

**Custom kernel with Maize (default).** Use a clean source tree, a full seed config, the kernel
build dependencies, `depmod`, Maize with `boot` support, and a static BusyBox.
Here the NVMe driver must be built in. Adjust the drivers to your hardware.

```sh
awaken kernel stage --kernel-tree /usr/src/linux --config ./working.config \
  --fragment ./laptop.fragment --busybox ./busybox --jobs 4 \
  --fs xfs --device "UUID=$root_uuid" --require-built-in EFI_PARTITION \
  --require-built-in BLK_DEV_NVME --output ./custom-boot
```

Awaken resolves the optional fragment with `olddefconfig` in a private
build directory and stops if Kconfig drops an edit. Maize checks early
drivers before compilation. Awaken builds the kernel and configured modules,
indexes them, and asks Maize for an initramfs. Include all early drivers in
the kernel. Check any early firmware requirements separately.

For Maize with encrypted root, use the **outer** LUKS UUID for `--device` and
add `--cryptsetup ./cryptsetup`. For LVM add `--lvm ./lvm --lv vg0/root`.
For unencrypted LVM use the PV partition device. Supply static tools.

**Custom kernel with dracut.** Install dracut and any required storage tools
in the build environment. The generator uses the staged kernel release and
modules. You can build without Maize or a static BusyBox. Use the UUID of
the **inner filesystem** for root.

```sh
awaken first-boot --kernel custom --initramfs dracut --storage plain --fs xfs
awaken kernel stage --kernel-tree /usr/src/linux --config ./working.config \
  --initramfs dracut --jobs 4 --require-built-in EFI_PARTITION \
  --fs xfs --device "UUID=$root_uuid" --output ./custom-boot
```

For encrypted storage add `--luks-uuid "$luks_uuid"`. For LVM add
`--lv vg0/root`. Awaken requests a generic image with host-only settings
disabled and an empty local configuration. After staging with `--apply`,
run `lsinitrd ./custom-boot/boot/awaken-*/initramfs` to review the
controller drivers, firmware, and unlock tools. Check dracut diagnostics
even if it exits successfully.

**Custom kernel with genkernel.** Install sys-kernel/genkernel on the build
machine. Use the inner filesystem UUID, plus a separate LUKS UUID and
VG/LV when applicable, as with dracut.

```sh
awaken first-boot --kernel custom --initramfs genkernel --storage plain --fs ext4
awaken kernel stage --kernel-tree /usr/src/linux --config ./working.config \
  --initramfs genkernel --jobs 4 --fs ext4 --device "UUID=$root_uuid" --output ./custom-boot
```

Add `--apply` to build. Awaken compiles the kernel and runs genkernel's
initramfs action with private boot, module, and cache directories. It supplies
its own configuration. Allow time to build helper tools such as BusyBox.
For repeated builds, create a dedicated private directory and add
`--genkernel-cache "$HOME/.cache/awaken-genkernel"` to the stage command.

```sh
mkdir -p -m 700 "$HOME/.cache/awaken-genkernel"
```

Genkernel can reuse helper archives there, including cryptsetup and LVM.
The cache contains executable build inputs. Use a trusted path with no
symlinks and keep it separate from the system genkernel cache. Awaken checks
ownership and mode, and locks the directory during the build. Preview is
read-only. Without the flag the cache disappears with the staging area.

Inspect the drivers and firmware, and ensure the target has an executable
`/usr/bin/test` for genkernel's init check. Keep a working boot entry.

**Moving to Maize.** Preview the change with Maize on PATH. Use the actual
kernel command line from the system you intend to migrate. Repeat `--config`
for literal settings in load order. Omit it to review just the command line.

```sh
awaken kernel migrate --from dracut --cmdline ./saved-cmdline --config ./dracut.conf --json
awaken kernel migrate --from genkernel --config /etc/genkernel.conf --cmdline /proc/cmdline --fs xfs --kernel-config ./working.config --tui
```

Review missing built-ins and the outer device before substituting trusted paths
in the preview commands. Migration never runs the old configuration or
changes the bootloader.

All routes accept `--fs btrfs --subvol @` for a root subvolume named `@`.

### Install on a mounted target

Review `awaken.json` and the staged GRUB configuration. Mount the destination
root, a separate unencrypted ext4 volume at its `/boot`, and a FAT EFI system
partition at its `/boot/efi`. Run from the installer with access to procfs,
sysfs, and the relevant device nodes and UUID links.

```sh
awaken kernel install --from ./custom-boot --target /mnt/gentoo
awaken kernel install --from ./custom-boot --target /mnt/gentoo --apply --tui
```

Awaken checks mount identities, the root device, and SHA-256 hashes.
For a linear LV on LUKS it verifies the LV, the active crypt mapping,
its LUKS UUID when supplied, and the underlying device in that order.
A missing or unexpected layer, or more than one backing device for a
selected mapping, blocks publication.

Use only trusted bundles. Hashes detect changes and provide no publisher identity.
Matching distribution config and module files can be reused. New files go
in first, followed by the unsigned `EFI/BOOT/BOOTX64.EFI` fallback loader.
An existing loader blocks installation. Awaken leaves NVRAM alone. Check
firmware boot order, Secure Boot policy, and fstab. Keep rescue media handy.
A power loss can leave partial files. BIOS GRUB and Extlinux are plan-only.

JSON uses `awaken.kernel-stage/v1`, `awaken.kernel-install/v1`, and
`awaken.kernel-error/v1`. Build progress goes to stderr.

### Rehearse in QEMU

Run as an ordinary user. Stage a test bundle with `--serial` and built-in
support for VirtIO PCI and block, the root filesystem, ext4, VFAT, serial
console, and devtmpfs. Encrypted and LVM roots also need device mapper
and the relevant crypto drivers. Use static Awaken and BusyBox, QEMU,
combined OVMF firmware, cpio, mke2fs, and mkfs.fat.

Choose `--fs ext4`, `--fs xfs`, or `--fs btrfs` when staging. Install the
corresponding mkfs tool on the host. To test a nested Btrfs subvolume, stage
with `--subvol @/root` and run the script with `--btrfs /path/to/static/btrfs`.
The installer creates the subvolume and leaves the top level without an
init. It checks that omitting the subvolume from the manifest blocks
installation (`SUBVOL-REJECT-PASS`).

| Root layout | Maize `--device` | dracut or genkernel | Extra rehearsal tools |
| --- | --- | --- | --- |
| Plain | `/dev/vda` or filesystem UUID | Filesystem UUID | None |
| LUKS | `/dev/vda` or LUKS UUID | Filesystem UUID and `--luks-uuid` | `--cryptsetup` |
| Linear LVM | `/dev/vda` | Filesystem UUID | `--lvm` |
| Linear LVM inside LUKS | `/dev/vda` or LUKS UUID | Filesystem UUID and `--luks-uuid` | Both |

Use `UUID=...` with `--device`. Use a distinct bare UUID for `--luks-uuid`.
For example, to test an encrypted LVM bundle, supply static tools for the
installer guest even if the staged image came from another generator.

```sh
python3 scripts/rehearse-kernel.py --bundle ./test-boot --awaken ./bin/awaken \
  --busybox ./busybox --firmware "$ovmf" --cryptsetup ./cryptsetup --lvm ./lvm
```

The first guest creates any requested storage layers on disposable disks.
For encrypted LVM it also verifies that omitting the LV from the manifest
blocks installation (`STACK-REJECT-PASS`). It installs the original bundle,
checks that a second install fails, and prints `INSTALL-PASS`.

The second guest boots through UEFI and GRUB without the installer or
filesystem seed disk. The harness answers the unlock prompt with a disposable
test passphrase. The test init checks that root starts read-only, remounts it,
writes and reads a probe, and returns it to read-only before `ROOT-PASS`.
These tests use software emulation. No physical disk or host key is needed.

### Rehearse legacy BIOS in QEMU

Use a kernel with built-in virtio PCI and block drivers, ext4, devtmpfs,
MBR, GPT, serial console, and initramfs support. Use static BusyBox and
Awaken binaries. The harness needs QEMU, SeaBIOS, cpio, sfdisk, mke2fs,
and either grub-mkimage or Extlinux.

```sh
python3 scripts/rehearse-bios.py --awaken bin/awaken --kernel ./linux \
  --busybox ./busybox --bios ./bios.bin --modules /usr/lib/grub/i386-pc
python3 scripts/rehearse-bios.py --awaken bin/awaken --kernel ./linux \
  --busybox ./busybox --bios ./bios.bin --extlinux /usr/bin/extlinux \
  --ldlinux /usr/lib/syslinux/modules/bios/ldlinux.c32 --mbr-dir /usr/lib/EXTLINUX \
  --libc /lib64/libc.so.6 --ldso /lib64/ld-linux-x86-64.so.2
```

Adjust paths to match the host. Add `--kvm` for acceleration. Each run
uses `awaken partition` to create disposable sparse 8 GiB disks from
the guide's plain ext4 layout. `sfdisk --verify` checks the resulting tables.
The Extlinux fixture installs the boot sector inside a setup VM and uses
ext4 `/boot` without `64bit` or `metadata_csum`. It writes the kernel
and initramfs as non-sparse files. Syslinux 6.04 reported an I/O error
loading a sparse initramfs populated by `mke2fs -d`. The same bytes
booted after a sequential copy. The GRUB fixture embeds a contiguous core
image directly. Both tests then boot from disk via SeaBIOS, inspect the
live table with Awaken, and mount the expected root read-only. Look for
`BIOS-mbr-PASS` and `BIOS-gpt-PASS`. This checks the boot path through
the fixture initramfs. It does not install a full Gentoo system.

### Boot a Gentoo stage3 in the guest

To exercise a real OpenRC userspace, add a trusted amd64 OpenRC stage3 and
the SHA-512 from its authenticated Gentoo DIGESTS file. Verify the signature
before supplying the digest. Use Python 3.11 or newer, a BusyBox with tar,
and a temporary directory with at least 10 GiB free. For encrypted roots,
LVM, or Btrfs subvolumes, supply the same static tools as above.

```sh
python3 scripts/rehearse-kernel.py --bundle ./test-boot --awaken ./bin/awaken \
  --busybox ./busybox --firmware "$ovmf" \
  --stage3 ./stage3.tar.xz --sha512 "$expected"
```

The host verifies the compressed file and decompresses up to 2 GiB of tar
data without extracting any archive entries. Inside the guest, `awaken plan`
checks the empty mount, the tar digest, and archive contents. BusyBox
extracts the stage. The installer writes UUID entries for the inner root
filesystem, ext4 `/boot`, and FAT `/boot/efi` in the guest's `/etc/fstab`.
A Btrfs root keeps its subvolume. The archive and seed disks are absent on
reboot.

- `MOUNTS-PASS` checks all three UUIDs and requires nonempty kernel and
  EFI loader files on their mounted filesystems.
- `OPENRC-PASS` requires the default runlevel, the installed init as PID 1,
  Gentoo package records, and a write and read on the expected root.
  The harness rejects OpenRC service failures even if the local check runs.

Stage3 guests use QEMU's CMOS clock with HPET disabled to avoid a virtual
RTC interrupt timeout in OpenRC's hwclock service. This disposable test
does not provision accounts or networking. BusyBox tar does not preserve
all extended attributes. Keep the rehearsal separate from real installations.

### Install initial packages offline

To exercise an encrypted LVM bundle with Arise, add a trusted static Arise
binary, a small Gentoo repository, and compatible local binary packages.
Choose packages absent from the stage3. Repeat `--package` for each
unversioned category/package name.

```sh
python3 scripts/rehearse-kernel.py --bundle ./test-boot --awaken ./bin/awaken \
  --busybox ./busybox --firmware "$ovmf" --cryptsetup ./cryptsetup --lvm ./lvm \
  --stage3 ./stage3.tar.xz --sha512 "$expected" --arise ./arise \
  --repository ./fixture/gentoo --binpkgs ./fixture/binpkgs \
  --package app-arch/lz4 --package dev-libs/snowball-stemmer
```

Keep Arise, the repository, and the binary cache within 256 MiB combined.
Include any dependencies missing from the stage3.

<details>
<summary>Prepare the two example packages on a compatible Gentoo machine</summary>

Use a fresh directory, a trusted Gentoo checkout with md5-cache, and a
machine with both packages installed. Adjust the repository path if needed.
Run this in a Bash script.

```bash
repo=/var/db/repos/gentoo
fixture=$PWD/fixture
mkdir -p "$fixture/gentoo" "$fixture/binpkgs" || exit 1
(
	cd "$repo" || exit 1
	cp -a --parents profiles licenses eclass metadata/layout.conf \
		app-arch/lz4 dev-libs/snowball-stemmer \
		metadata/md5-cache/app-arch/lz4-[0-9]* \
		metadata/md5-cache/dev-libs/snowball-stemmer-[0-9]* "$fixture/gentoo/"
) || exit 1
for cp in app-arch/lz4 dev-libs/snowball-stemmer; do
	arise --binpkg-dir "$fixture/binpkgs" quickpkg --gpkg "$cp" || exit 1
done
```

</details>

Inside the disposable guest, Arise indexes the repository, saves a preview,
and applies that plan with `--usepkgonly --binpkg-respect-use`. There is no
network or source fallback. A separate disposable 2 GiB work disk keeps
Arise's free-space check in force even on a small root. A rejected preview
stops the rehearsal before boot installation. Look for `PROVISION-PASS`
after installation and `ARISE-PASS` after reboot. The second check verifies
each package's installed files and its entry in `/var/lib/portage/world`.
Arise itself runs from `/awaken-lab` as a test tool.

Run `python3 -B -m unittest discover -s scripts` for checks without booting
a guest. Install `qemu-img` to include the QCOW2 round trip.

### Build a bootable image and a stage4

Run as an ordinary user. The image builder creates an amd64 UEFI guest
from a trusted OpenRC stage3. Use a plain ext4, XFS, or Btrfs bundle staged with
`--device UUID=...`, a unique filesystem UUID, and `--serial`. Include
GPT, VirtIO PCI, block, and network drivers, IPv4, and packet sockets
in the kernel. LVM and LUKS remain rehearsal-only layouts. Encrypted
rehearsals use a disposable test passphrase.

For example, start with a full kernel config and a static BusyBox.
Keep the same UUID when you repeat this preview with `--apply`.

```sh
root_uuid=$(uuidgen) || exit 1
bin/awaken kernel stage --kernel-tree /usr/src/linux --config ./cloud.config \
  --busybox ./busybox --serial --fs ext4 --device "UUID=$root_uuid" \
  --require-built-in EFI_PARTITION --require-built-in VIRTIO_PCI \
  --require-built-in VIRTIO_BLK --require-built-in VIRTIO_NET \
  --require-built-in INET --require-built-in PACKET --output ./cloud-boot
```

Install sfdisk in addition to the rehearsal dependencies. Use QEMU with
user networking and allow 24 GiB free under the output parent. Choose a
new directory name. Only give the builder a public key. Add `--qcow2`
with `qemu-img` installed to export both formats. The builder checks the
QCOW2 structure, compares its contents with the raw disk, and boots a
writable overlay backed by the QCOW2 file.

```sh
python3 scripts/rehearse-kernel.py --bundle ./cloud-boot --awaken ./bin/awaken \
  --busybox ./busybox --firmware "$ovmf" \
  --stage3 ./stage3.tar.xz --sha512 "$expected" \
  --image ./kestrel --hostname kestrel --user alex --authorized-key ./login.pub &&
(cd ./kestrel && sha512sum -c SHA512SUMS)
```

Add the offline Arise package arguments above to seed applications.
The temporary cache, partial repository, and test programs stay outside
the published system. The example gives `alex` a wheel account without
root access. For a machine administered entirely over SSH, explicitly
add `--allow-root-key` if this key should also grant root access.

| Output | Use |
| --- | --- |
| `gentoo.raw` | Single GPT disk with an EFI partition, ext4 boot, and the selected root filesystem. Use UEFI with Secure Boot off, VirtIO, and DHCP. |
| `gentoo.qcow2` | Standalone disk with no backing file, requested with `--qcow2`. |
| `stage4.tar` | Pre-boot filesystem archive with package records, boot files, and the configured login. Review with `awaken plan --stage4` before restoring. |
| `SHA512SUMS` | Checksums of every published artifact. Authenticate the source separately. |

The installer kernel mounts a disposable copy to add a startup probe.
The test boots that copy with restricted QEMU networking. It checks the mounts, hostname, user, DHCP address,
SSH service, and optional packages before publishing the directory.
It allows 30 seconds for DHCP after the service starts. The archive check
rejects unexpected authorized keys, SSH host keys, a machine ID, and
leftover test files.
All exports are captured before SSH host keys are generated.
By default they contain your hostname, authorized public key, and filesystem UUIDs.
Treat them as private, single-machine artifacts. A tar archive needs a
restore step and matching filesystem UUIDs before booting. The builder does
not import provider metadata, resize partitions, or upload to a cloud.
BusyBox stage extraction does not preserve all extended attributes.

### Deploy a template with a separate login disk

Use `--nocloud` to give each copy of a machine its own hostname and SSH
key. Awaken creates the seed itself. The image builder still uses
`mkfs.fat` for the EFI system partition. The example also opts
into first-boot growth. Omit `--grow-root` for a fixed 4 GiB root.

```sh
python3 scripts/rehearse-kernel.py --bundle ./cloud-boot --awaken ./bin/awaken \
  --busybox ./busybox --firmware "$ovmf" \
  --stage3 ./stage3.tar.xz --sha512 "$expected" \
  --image ./fleet --user alex --hostname kestrel --authorized-key ./login.pub \
  --nocloud --grow-root &&
(cd ./fleet && sha512sum -c SHA512SUMS)
```

To reuse a guide profile with the ext4 bundle above, create one with
matching kernel and filesystem choices.

```sh
bin/awaken guide --batch --hostname kestrel --user alex --storage plain \
  --fs ext4 --kernel custom --login nocloud --save ./server.json
```

In the image command, replace `--user alex --hostname kestrel` and
`--nocloud` with `--profile ./server.json`. Keep `--authorized-key` for
the seed. Image profiles require plain storage, GRUB UEFI, and DHCP.
For an on-premises image with a fixed hostname and key, select `--login ssh`
and omit `--grow-root`. Plan separate administrator access for either option.

Use `--kvm` for trusted inputs on an amd64 host with working KVM. The
default uses software emulation. The builder boots a disposable copy
with the generated `seed.img` and checks expansion on an extra 512 MiB
when requested. The disks and tar keep a placeholder hostname and
contain no seed key. They retain the login name, root access policy, and
filesystem UUIDs. Keep disks cloned from this template on separate guests.

1. Keep the original raw or QCOW2 disk pristine. Import a copy as a UEFI VirtIO disk
   (`/dev/vda`, 512-byte sectors). Increase its virtual capacity before
   first boot if you opted into growth. Use VirtIO networking with DHCP.
2. Attach `seed.img` as the **second, read-only VirtIO disk** (`/dev/vdb`).
   Protect access to the VM's disk configuration. Whoever supplies the
   first valid seed controls the login. With `--allow-root-key` on the
   template, that key also controls root.
3. Boot, check the hostname and mounts over SSH, and detach the seed
   when the guest is shut down. Further boots use the saved identity.
   To rotate access, update `/var/lib/awaken-cloud/keys/LOGIN` and any
   separate root key. Replacing the seed has no effect.

For a second machine, copy the pristine disk and generate a fresh seed.
Preview first, then add `--apply`. Use `--json` for `awaken.seed/v1` or
`--tui` for a terminal review. The preview shows the key fingerprint.

```sh
bin/awaken cloud seed --instance-id vm-002 --hostname merlin \
  --authorized-key ./merlin.pub --output ./merlin.img
```

Awaken supports a narrow [NoCloud seed format](https://docs.cloud-init.io/en/latest/reference/datasources/nocloud.html).
An 8 MiB FAT16 disk labelled `CIDATA` carries JSON `meta-data` with
`instance-id`, `local-hostname`, and a one-element `public-keys` array.
Use a plain Ed25519 public key and empty `user-data`. The guest rejects
unknown metadata fields and nonempty user, vendor, or network data.
It runs no supplied scripts and does not contact a metadata server.

Seed creation needs only Awaken and the public key. First boot requires
kernel VFAT support, procfs, sysfs, and the read-only block device. Awaken
checks the directory label before mounting and refuses conflicting labels.
Older FAT12 seeds created by Awaken still work. Only attach trusted media.
Anyone who supplies the first accepted seed can choose the login key.

If SSH stays down, check the serial console for `awaken-cloud` errors.
Correct the device or seed and reboot. After setup begins, retry with
the original identity. A pending record protects interrupted setup
from key substitution. Successful setup saves the instance ID, hostname,
and fingerprint in `/var/lib/awaken-cloud/instance.json`.

Growth requires the builder's three-partition GPT layout with a plain
root on `/dev/vda3` and a disk up to 16 TiB. The service checks the mounted
devices, filesystem, root UUID, resize tool, and partition layout before
using sfdisk and partx. Growth retains an independent `blkid` check.
It never shrinks a partition.

| Root | Stage the bundle with | Resize tool in the guest |
| --- | --- | --- |
| ext4 | `--fs ext4` | `resize2fs` |
| XFS | `--fs xfs` | `xfs_growfs` |
| Btrfs | `--fs btrfs` and optionally `--subvol @/root` | `btrfs` on a single-device filesystem |

Install the tool in the guest or supply a trusted static executable to
the builder with `--xfs-growfs ./xfs_growfs` or `--btrfs ./btrfs`.
A Btrfs subvolume always requires the builder's `--btrfs` argument.
When growth is enabled, supplied tools stay in the image under
`/usr/local/libexec/awaken-growth/`. Maintain those copies yourself.

### Rehearse a deployment locally

Use the template above with the matching login and filesystem. Install
OpenSSH client tools, QEMU, and `qemu-img`. Use only trusted
images and firmware.
The test verifies the disk against the adjacent `SHA512SUMS`, creates
temporary keys and 6 GiB overlays, and forwards SSH on loopback only.

```sh
python3 scripts/rehearse-cloud.py --disk ./fleet/gentoo.raw \
  --firmware "$ovmf" --awaken ./bin/awaken --user alex --fs ext4 --grow-root
```

Choose `gentoo.qcow2` to test that export. Match `--subvol` to the bundle.
Omit `--grow-root` to expect a fixed 4 GiB partition. Add `--kvm` for
acceleration or `--json` for machine-readable results.

Two guests must keep SSH disabled, one without a seed and one with a
conflicting FAT label. A third guest must accept its own key and reject
the other key across three boots
with the original, replaced, and detached seed. The final guest must
accept the other key and generate a different SSH host key. The test
checks the mounted filesystem, subvolume, partition size, and usable
capacity over SSH. It stops disposable VMs after syncing the filesystem.
It does not upload images or configure a provider.

### Boot test coverage

All 36 small-init combinations booted through OVMF and GRUB under QEMU
TCG with the same amd64 Linux 7.3.0-gentoo kernel. Each cell covers plain,
LUKS2, linear LVM, and linear LVM inside LUKS2 on one root disk.

| Filesystem | Maize | dracut 111 | genkernel 4.3.17 |
| --- | --- | --- | --- |
| ext4 | 4/4 | 4/4 | 4/4 |
| XFS | 4/4 | 4/4 | 4/4 |
| Btrfs `@/root` | 4/4 | 4/4 | 4/4 |

All nine encrypted LVM cases also rejected a manifest that omitted the LV.

These five full boots used Gentoo's
`stage3-amd64-openrc-20260906T170102Z.tar.xz`. Each reached the OpenRC
default runlevel, verified all three mounts, and passed the write check.
The package runs installed and verified both example GPKGs.

| Initramfs | Filesystem | Root layout | Offline packages |
| --- | --- | --- | --- |
| Maize | Btrfs `@/root` | LVM inside LUKS2 | No |
| dracut | XFS | Plain | No |
| Maize | XFS | Plain | Yes |
| genkernel | ext4 | Linear LVM | Yes |
| Maize | XFS | LVM inside LUKS2 | Yes |

A separate Maize image test used the same stage3 with a plain ext4 root,
VirtIO, DHCP, and both example packages. The stage4 contained 298 installed
records and two world entries. Restoring the tar to fresh partitions with
matching UUIDs produced a second UEFI-bootable disk. Both guests accepted
the configured user key, denied root SSH, and generated distinct SSH host
keys. A separate run verified the explicit `--allow-root-key` option.
These tests ran on QEMU with OVMF. Cloud provider imports remain untested.

The [deployment rehearsal](#rehearse-a-deployment-locally) passed all
20 boots on local QEMU 10.0.13 with KVM, OVMF, VirtIO, and DHCP. Each
template started with a 4 GiB root on a disk enlarged to 6 GiB. The
reported sizes below are partition sizes before filesystem overhead.

| Template | Root | Growth | Root after boot | Boots passed |
| --- | --- | --- | ---: | ---: |
| Raw | ext4 | Off | 4,096 MiB | 5/5 |
| QCOW2 | ext4 | On | 5,758 MiB | 5/5 |
| QCOW2 | XFS | On | 5,758 MiB | 5/5 |
| QCOW2 | Btrfs `@/root` | On | 5,758 MiB | 5/5 |

Each QCOW2 file passed `qemu-img check` and compared equal to its raw
disk. All four stage4 archives retained their expected UUID mounts and
growth settings. The ext4 QCOW2 build also verified the two offline
Arise packages after boot.

Changing only the EFI filesystem ID on a copy of the encrypted Btrfs guest
still let GRUB boot. The rehearsal caught the missing `/boot/efi` mount.
Verify your actual controller, firmware, and init before changing the
default boot entry.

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

When testing the two development branches before the pinned Gentooling
commit is available upstream, use a temporary Go workspace. With the
matching `awaken` and `gentooling` checkouts in a fresh parent directory,
run these commands from that parent. The replacement keeps Go from
trying to fetch the unpublished revision.

```sh
go work init ./awaken
go work edit -replace=github.com/airencracken/gentooling=./gentooling
make -C awaken build tui
```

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

`awaken plan` is read-only. The mounted installer leaves partitioning,
formatting, and stage extraction to the operator. The image builder works
only on newly created virtual disks.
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
