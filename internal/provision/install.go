// SPDX-License-Identifier: GPL-3.0-only
package provision

import "strings"

// GNU tar can report metadata loss on stderr and still exit successfully.
// Leave the diagnostic inside the guest. Never echo untrusted archive paths.
const extractStage = `extract_stage() {
	stage-tar --extract --file="$1" --use-compress-program=xz --numeric-owner \
		--same-permissions --delay-directory-restore --acls --xattrs \
		--xattrs-include='*' -C "$2" 2>"$3" && test ! -s "$3"
}`

func (s *System) install(b *strings.Builder, verify bool) {
	b.WriteString(`step=media
run mkdir /media
run mount -n -t ext4 -o ro,noload /dev/vdb /media
umask 022
`)
	if !verify {
		b.WriteString(`step=stage3-check
if test -d /mnt/lost+found; then run rmdir /mnt/lost+found; fi
run awaken plan --target /mnt --stage3 /media/stage3.tar.xz --sha512 ` + s.SHA512 + ` --json
step=stage3-extract
` + extractStage + `
run extract_stage /media/stage3.tar.xz /mnt /tmp/stage-errors
run test -x /mnt/sbin/init
`)
	}
	if len(s.Packages) > 0 {
		b.WriteString(`step=packages
run mkdir /tools
run mount -t tmpfs tmpfs /tools
run cp /media/arise /tools/arise
run chmod 0755 /tools/arise
run cp /media/packages /tools/packages
`)
		if !verify {
			b.WriteString(`run mkdir -p /mnt/var/db/repos /mnt/var/cache/binpkgs /mnt/var/tmp/arise
run mkdir /mnt/var/db/repos/gentoo
run mount -o bind /media/gentoo /mnt/var/db/repos/gentoo
run mount -o bind /media/binpkgs /mnt/var/cache/binpkgs
# Replacements capture the original package before writing. Only the
# disposable recovery store needs write access inside the package cache.
run mount -t tmpfs -o mode=0700 tmpfs /mnt/var/cache/binpkgs/.arise-recovery
run mount -t tmpfs -o size=2048m tmpfs /mnt/var/tmp/arise
run ln -s /proc/self/fd /dev/fd
`)
		} else {
			b.WriteString(`run test ! -e /mnt/var/db/repos/gentoo
run test ! -e /mnt/var/cache/binpkgs/.arise-recovery
`)
		}
		b.WriteString(`run mount -o bind /tools /mnt/run
run mount -o bind /dev /mnt/dev
run mount -t proc proc /mnt/proc
run mount -t sysfs sysfs /mnt/sys
run chroot /mnt /bin/bash --noprofile --norc <<'ARISE'
export PATH=/usr/bin:/bin:/usr/sbin:/sbin HOME=/root USER=root LOGNAME=root LANG=C SHELL=/bin/bash
unset LD_LIBRARY_PATH
cd /run || exit 1
mapfile -t packages < packages && (( ${#packages[@]} )) || exit 1
`)
		if !verify {
			b.WriteString(`db=(--db /var/tmp/arise/index)
opts=(--jobs 1 --usepkgonly --binpkg-respect-use)
./arise "${db[@]}" index &&
./arise "${db[@]}" "${opts[@]}" --pretend --save-plan /run/plan.json install "${packages[@]}" &&
./arise "${db[@]}" "${opts[@]}" --approve-plan /run/plan.json install "${packages[@]}" || exit 1
`)
		}
		b.WriteString(`for cp in "${packages[@]}"; do
 ./arise installed --has "$cp" &&
 ./arise installed --check "$cp" &&
 grep -Fxq "$cp" /var/lib/portage/world || exit 1
done
ARISE
run umount /mnt/sys
run umount /mnt/proc
run umount /mnt/dev
run umount /mnt/run
`)
		if !verify {
			b.WriteString(`run umount /mnt/var/tmp/arise
run umount /mnt/var/cache/binpkgs/.arise-recovery
run umount /mnt/var/cache/binpkgs
run umount /mnt/var/db/repos/gentoo
run rmdir /mnt/var/db/repos/gentoo
`)
		}
	}
	b.WriteString("step=system-mounts\n")
	if !verify {
		extra := ""
		if s.AllowRoot {
			extra = " --allow-root-key"
		}
		b.WriteString(`run mount -n -t ext4 /dev/vda2 /mnt/boot
run mkdir /mnt/boot/efi
run mount -n -t vfat /dev/vda1 /mnt/boot/efi
step=install
run awaken install --profile /media/machine.json --target /mnt --from /media/bundle --authorized-key /media/login.pub` + extra + ` --apply
run sync
`)
	} else {
		b.WriteString(`run mount -n -t ext4 -o ro,noload /dev/vda2 /mnt/boot
run mount -n -t vfat -o ro /dev/vda1 /mnt/boot/efi
step=installed-files
run test -x /mnt/sbin/init
run grep -Fxq '` + s.Machine.Hostname + `' /mnt/etc/hostname
run cmp /media/login.pub /mnt/home/` + s.Machine.User + `/.ssh/authorized_keys
run grep -q '^UUID=.* / ` + s.Machine.FS + ` ' /mnt/etc/fstab
run grep -q '^UUID=.* /boot ext4 ' /mnt/etc/fstab
run grep -q '^UUID=.* /boot/efi vfat ' /mnt/etc/fstab
for path in boot/efi/EFI/BOOT/BOOTX64.EFI ` + s.Boot.Dir + `/linux ` + s.Boot.Dir + `/initramfs ` + s.Boot.Dir + `/grub.cfg; do
 run cmp "/media/bundle/$path" "/mnt/$path"
done
`)
		if s.AllowRoot {
			b.WriteString("run cmp /media/login.pub /mnt/root/.ssh/authorized_keys\n")
		} else {
			b.WriteString("run test ! -e /mnt/root/.ssh/authorized_keys\n")
		}
		if s.Machine.Init == "systemd" {
			b.WriteString(`step=services
run test -f /mnt/etc/machine-id
run test ! -s /mnt/etc/machine-id
for unit in sshd systemd-networkd; do
 run test -L /mnt/etc/systemd/system/multi-user.target.wants/$unit.service
done
run test -L /mnt/etc/systemd/system/sysinit.target.wants/systemd-resolved.service
run test -s /mnt/etc/systemd/network/20-awaken.network
`)
		} else {
			b.WriteString(`run test -L /mnt/etc/runlevels/default/sshd
run test -L /mnt/etc/runlevels/default/dhcpcd
`)
		}
	}
	b.WriteString(`run umount /mnt/boot/efi
run umount /mnt/boot
run umount /media
`)
}
