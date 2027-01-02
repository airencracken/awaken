# Build an Awaken USB image

Use this for a first look at an amd64 PC. The builder writes a **new ISO**
and checksum in a trusted directory, without root, loop devices, or mounts.
It never writes a USB stick or partitions a target.

## Prepare the inputs

Install Python 3.11 or later, GnuPG with gpgv, xorriso (tested with 1.5.6),
and util-linux sfdisk. Allow 12 GiB free beside the output. Use a directory
that supports hard links and large files. Keep the original ISO as a fallback.

Download the [Gentoo LiveGUI ISO](https://distfiles.gentoo.org/releases/amd64/autobuilds/current-livegui-amd64/)
and its matching .asc file. Keep the dated filenames. The script verifies
the ISO and optional archives with the installed Gentoo release keys in
/usr/share/openpgp-keys/gentoo-release.asc. On another distribution pass
--keys with an independently trusted armored copy.

Put your own trusted static amd64 TUI builds of awaken, arise, and maize
in ./tools. The builder checks ELF headers without executing the binaries.
The Gentoo signatures cover the upstream inputs only. Authenticate local
binaries and any binary packages separately before adding them.

## Build and verify

Run this example from the Awaken checkout, adjusting the release date.

~~~sh
python3 scripts/build-livegui.py \
  --iso livegui-amd64-20261231T001550Z.iso \
  --tools ./tools --output awaken-livegui-amd64.iso || exit 1
sha256sum -c awaken-livegui-amd64.iso.sha256 || exit 1
~~~

Add any of these options to the build command for offline use.

| Option | Input |
| --- | --- |
| --stage3 FILE | Dated [OpenRC](https://distfiles.gentoo.org/releases/amd64/autobuilds/current-stage3-amd64-openrc/) or systemd amd64 .tar.xz with adjacent .asc |
| --snapshot FILE | [gentoo-YYYYMMDD.tar.xz](https://distfiles.gentoo.org/snapshots/) with adjacent .gpgsig |
| --helpers DIR | Static busybox, cryptsetup, and lvm under those names |
| --binpkg FILE | Trusted category/package/name.gpkg.tar, repeatable |

The script checks BIOS, GPT, and EFI boot metadata and reads the additions
back from the finished image. The tested 20261231T001550Z release uses
dracut's live updates hook. The original kernel, initramfs, GRUB menu, and
compressed root remain intact. The PC image omits Apple's HFS+ layout.
There is no new Secure Boot signing. Boot-test new upstream releases
before relying on them, since their live update mechanism can change.

## First boot

Write the ISO as a whole-disk image to an expendable USB drive large enough
for the file. Verify the destination carefully. Use the normal **Boot LiveCD**
entry and leave the stick attached. In KDE search for **Awaken installation
guide** or open Konsole and run the following.

~~~sh
cat /opt/awaken/README.txt
awaken disks --tui
maize watch --once
awaken guide --tui
~~~

The live session includes the tools on PATH. Optional static helpers live
in /opt/awaken/helpers. The larger files stay on the boot medium. Check
them before use.

~~~sh
(cd /run/initramfs/live/awaken && sha256sum -c SHA256SUMS)
~~~

For a wireless trial, use the network menu or nmtui. Check the driver,
radio state, DNS, and reconnection before preparing any disks. The live
network settings do not carry over to the installed system. Keep a local
console login available until Wi-Fi works after reboot. The guide only
plans the installation. Read the [installation steps](../README.md#start-a-guided-installation)
before preparing storage.

## What we tested

Two builds with the same inputs and xorriso 1.5.6 matched byte for byte.
The December 31, 2026 OpenRC stage3 and repository snapshot were included
with their verified signatures, along with two local test packages, lz4
and snowball-stemmer. The kernel, initramfs, GRUB configuration, EFI
image, and compressed root matched the upstream ISO by SHA-256.

Under QEMU/KVM, the image booted from read-only USB storage to KDE with
both SeaBIOS and OVMF. We launched the guide from KDE, ran all three tools,
and verified the kit checksums in the guest. No network or target disks
were attached. These checks do not establish physical Wi-Fi support or
a complete offline installation.
