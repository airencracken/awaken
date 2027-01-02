# Changelog

## v0.2.0

- Inspect an interrupted installation with `awaken resume --target /mnt/gentoo`. Run `awaken doctor --target /mnt/gentoo` before rebooting. Both commands use Gentooling 0.14.0 and leave the mounted system unchanged.
- Rehearse interrupted installations in a guest. Build a private live USB with the [LiveGUI kit](https://github.com/airencracken/awaken/blob/v0.2.0/scripts/livegui.md), offline archives, and optional terminal assistants. No assistant or account is included in the release binaries.

## v0.1.0

- Restore stage3 ACLs and extended attributes with GNU tar in system
  images. Extraction warnings stop publication.
- Catch a broken GRUB executable before compiling a custom kernel.
  Rehearse fresh Maize builds with `scripts/rehearse-system.py --kernel-tree`
  and `--repeat`, then check the running kernel release over SSH.

- Choose OpenRC or systemd in the installation guide and first-boot
  planner. The systemd path configures networkd, resolved, and SSH
  for a fresh Gentoo stage3.
- Build an amd64 GRUB UEFI system image from a guide profile, a pinned
  stage3, and a staged boot bundle. Add local binary packages with Arise.
  Rehearse firmware boot and SSH access on disposable QEMU disks.

- Preview storage from a guide profile with `awaken provision`. Create a
  new raw image with ext4, XFS, or Btrfs, optional LUKS2 and linear LVM,
  and verify it in a second read-only QEMU guest.

- Draft a partition table in the terminal or with repeatable CLI edits.
  Undo changes, replay a JSON preview, or create a new verified raw image.
  The SeaBIOS rehearsals now boot disks partitioned by Awaken.

- Inspect GPT and MBR partitions, boot flags, and gaps on a selected
  disk or raw image in text, JSON, or the interactive disk browser.
- Plan GRUB BIOS and Extlinux on MBR or GPT, save the choice in a guide
  profile, and rehearse both layouts on disposable SeaBIOS guests.

- Create NoCloud login disks with the static Awaken binary. First boot
  checks the read-only device and FAT labels directly. The cloud rehearsal
  now verifies that conflicting labels keep SSH disabled.
- Use `awaken disks` for the install guide's initial storage review.

- Identify storage directly on rescue media with `awaken disks --disk
  /dev/NAME --probe`. Whole-disk planning stops on unrecognized data
  or a failed read. Verify mounted volumes and generate fstab without
  relying on udev UUID links.

- Inspect partitions, active encryption, logical volumes, mounts, and swap
  with `awaken disks`, `--json`, or `--tui`. Use `guide --disk /dev/NAME`
  for a read-only capacity estimate. Existing storage blocks the plan.
- Use Gentooling for disk discovery and parsing active LUKS mapping IDs.

- Estimate a GPT layout in `awaken guide --disk-size 512GB`. Choose the
  root LV name and size, see remaining VG space, and check active LUKS2
  and LVM layers before stage3 extraction.

- Plan an amd64 OpenRC installation with `awaken guide`. Use text prompts,
  the optional TUI, or scripted JSON. Follow Handbook links and check the
  empty root and stage3 before extraction.
- Reuse a saved machine profile with `awaken install` or the image builder.
  Check storage and kernel choices against the boot bundle. Supply keys
  and write approval separately.

- Export standalone QCOW2 disks alongside raw images with `--qcow2`.
  Boot-test ext4, XFS, and single-device Btrfs images, including subvolumes.
  Check SSH access, instance isolation, and optional first-boot expansion
  on local QEMU guests with `scripts/rehearse-cloud.py`.
- Avoid rejecting a successful rehearsal when a timestamped kernel message
  lands between a serial confirmation and its newline.

- Build a NoCloud template with `--nocloud` and create separate CIDATA
  disks with `awaken cloud seed`. Opt into first-boot growth with
  `--grow-root`. Use `--kvm` to accelerate trusted QEMU rehearsals.

- Finish a mounted OpenRC stage3 with `awaken install`. Preview UUID
  mounts, a wheel account, optional DHCP and key-only SSH, and the boot
  bundle in text, JSON, or the terminal review.
- Export a single-disk UEFI image and a matching pre-boot stage4 archive
  from the QEMU rehearsal with `--image`. Check a separate test boot
  before publishing either artifact.

- Check the actual LUKS and LVM layers before publishing boot files. Rehearse
  plain, encrypted, and linear LVM roots on ext4, XFS, or Btrfs in QEMU.
- Boot a verified amd64 OpenRC stage3 in the disposable rehearsal guest.
  Verify the root, /boot, and EFI mounts by UUID after reboot, including
  on encrypted LVM. Optionally install local binary packages through
  Arise and check their files and world entries after boot.
- Reuse trusted genkernel helper builds with `kernel stage --genkernel-cache DIR`.
  Staging still uses a temporary cache by default.

- Choose Maize, dracut, or genkernel for a custom kernel with `--initramfs` or **d**
  in the first-boot planner. Distribution kernels reuse the supplied image.
- Preview a move from dracut or genkernel to Maize with `awaken kernel migrate`.

- Stage a custom kernel, modules, and Maize initramfs or reuse a distribution
  kernel with its initramfs. Preview the mounted target and install an
  unsigned GRUB UEFI fallback without replacing an existing loader.

- Choose a binary or custom kernel for first boot. Review suggested fixes
  for disabled boot requirements and optionally save a Kconfig fragment.
- Open Maize from the Kernel tab or use `awaken kernel watch` to identify
  missing drivers. Protect occasional hardware with a saved watch log.

- Search and preview kernel choices through `awaken kernel` with Maize.
- Plan an amd64 OpenRC installation with `awaken first-boot`. Review
  storage, bootloader, and initial package choices in the CLI, JSON, or
  optional TUI. Keep desktop changes separate from the first boot.
- Check an existing kernel config against the proposed storage layers.
  Review missing settings and modules that need to be in the initramfs.

## v0.0.1

First developer preview. Awaken reviews a mounted Gentoo destination and a
stage3 installation archive or stage4 backup. It leaves the system untouched.

- Check for missing mounts, nested filesystems, existing files, and read-only
  destinations. Awaken refuses the running root.
- Inspect archive metadata and check a SHA-512 digest from a trusted source.
  A matching checksum alone cannot establish who published an archive.
- Review the same findings in plain text, JSON (`awaken.plan/v1`), or the
  optional Bubble Tea interface. Use `awaken --version` to identify a build.

Try `awaken plan --target /mnt/gentoo` or `awaken-tui plan --target /mnt/gentoo --tui`.
A blocked plan exits with status 1. Awaken cannot partition disks, format
filesystems, extract archives, or install a bootloader.
