#!/bin/busybox sh
# SPDX-License-Identifier: GPL-3.0-only
# Test-only PID 1 in the disposable Maize rescue guest.
if [ "$$" != 1 ] || [ ! -f /trial-settings ] || [ ! -x /arise ]; then
	exit 2
fi
export PATH=/bin:/ HOME=/root LC_ALL=C
umask 077
step=devices
fail() {
	echo "TRIAL-FAIL $step"
	/bin/busybox reboot -f
	exit 1
}
run() { "$@" || fail; }
run /bin/busybox mount -t devtmpfs devtmpfs /dev
run /bin/busybox mount -t proc proc /proc
run /bin/busybox mount -t sysfs sysfs /sys
run /bin/busybox --install -s /bin
run grep -qw 'rdinit=/trial-init' /proc/cmdline
read -r phase volume release folder manager < /trial-settings || fail
run test ! -e /dev/vdb
run test -b /dev/vda3
case "$phase" in
	inspect|verify)
		run grep -qx 1 /sys/block/vda/ro
		set -- --readonly
		xfs=ro,norecovery
		ext=ro,noload
		fat=ro
		;;
	interrupt|restore)
		run grep -qx 0 /sys/block/vda/ro
		set --
		xfs=rw
		ext=rw
		fat=rw
		;;
	*) fail ;;
esac
step=unlock
run cryptsetup open "$@" --type luks2 --key-file /secret /dev/vda3 trial
run rm /secret
step=activate
cfg='devices { filter = [ "a|^/dev/mapper/trial$|", "r|.*|" ] } activation { udev_sync = 0 udev_rules = 0 }'
run lvm vgchange --config "$cfg" -ay "${volume%/*}"
run mount -n -t xfs -o "$xfs" "/dev/$volume" /mnt
report() {
	step=$1
	expected=$2
	shift 2
	"$@" > /tmp/result
	status=$?
	test "$status" -eq "$expected" || fail
	echo "TRIAL-REPORT $step"
	run cat /tmp/result
	echo
}
if [ "$phase" = inspect ]; then
	report before-mount 1 /awaken resume --target /mnt --json
fi
step=boot-mounts
run mount -n -t ext4 -o "$ext" /dev/vda2 /mnt/boot
run mount -n -t vfat -o "$fat" /dev/vda1 /mnt/boot/efi
image=/mnt/$folder/initramfs
loader=/mnt/boot/efi/EFI/BOOT/BOOTX64.EFI
service=/mnt/etc/runlevels/default/dhcpcd
if [ "$manager" = systemd ]; then
	service=/mnt/etc/systemd/system/multi-user.target.wants/systemd-networkd.service
fi
info=/mnt/lib/modules/$release/modules.builtin.modinfo
fw=/mnt/lib/firmware/awaken-rehearsal.bin

# VirtIO needs no external firmware. Give its PCI driver a synthetic
# declaration in RAM without editing the installed kernel indexes.
firmware_fixture() {
	step=firmware-fixture
	run cp "$info" /tmp/modinfo
	printf '\000virtio_pci.firmware=awaken-rehearsal.bin\000' >> /tmp/modinfo || fail
	run mount -o bind /tmp/modinfo "$info"
}
case "$phase" in
	interrupt)
		step=withhold-files
		run test -s "$image"
		run test -s "$loader"
		run test -L "$service"
		for p in "$image" "$loader" "$service"; do
			run test ! -e "$p.pending"
			run test ! -L "$p.pending"
			run mv "$p" "$p.pending"
		done
		run test ! -e "$fw"
		run test ! -L "$fw"
		;;
	inspect|verify)
		code=0
		if [ "$phase" = inspect ]; then
			code=1
			firmware_fixture
		fi
		report resume "$code" /awaken resume --target /mnt --json
		report doctor "$code" /awaken doctor --target /mnt --running --module-release "$release" --json
		report network 0 env ROOT=/mnt /arise --json doctor network
		report drivers 0 /maize compare --running --target /mnt --module-release "$release" --json
		if [ "$phase" = inspect ]; then run umount "$info"; fi
		;;
	restore)
		step=restore-files
		for p in "$image" "$loader" "$service"; do
			run test ! -e "$p"
			run test ! -L "$p"
			run mv "$p.pending" "$p"
		done
		firmware_fixture
		created=no
		if [ ! -d /mnt/lib/firmware ]; then
			run mkdir /mnt/lib/firmware
			created=yes
		fi
		run test ! -e "$fw"
		run test ! -L "$fw"
		printf 'fixture only\n' > "$fw" || fail
		report supplied 0 /maize compare --running --target /mnt --module-release "$release" --json
		run rm "$fw"
		if [ "$created" = yes ]; then run rmdir /mnt/lib/firmware; fi
		run umount "$info"
		;;
esac
step=close
run sync
run umount /mnt/boot/efi
run umount /mnt/boot
run umount /mnt
run lvm vgchange --config "$cfg" -an "${volume%/*}"
run cryptsetup close trial
run sync
echo "TRIAL-PASS $phase"
/bin/busybox reboot -f
