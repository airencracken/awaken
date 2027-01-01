// SPDX-License-Identifier: GPL-3.0-only
package plan

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"unicode"
)

type Choices struct {
	Init             string `json:"init,omitempty"`
	Initramfs        string `json:"initramfs"`
	Fragment         string `json:"fragment,omitempty"`
	Kernel           string `json:"kernel"`
	Tree             string `json:"kernel_tree,omitempty"`
	WatchLog         string `json:"watch_log,omitempty"`
	ReferenceModules string `json:"reference_modules,omitempty"`
	Storage          string `json:"storage"`
	LV               string `json:"logical_volume,omitempty"`
	FS               string `json:"filesystem"`
	Table            string `json:"table,omitempty"`
	Loader           string `json:"loader"`
	Session          string `json:"session"`
}

var (
	Kernels     = []string{"binary", "custom"}
	Storage     = []string{"luks-lvm", "luks", "lvm", "plain"}
	Filesystems = []string{"xfs", "ext4", "btrfs"}
	Tables      = []string{"gpt", "mbr"}
	Loaders     = []string{"grub-efi", "grub-bios", "extlinux"}
	Sessions    = []string{"console", "x-elogind", "x-no-elogind"}
)

// Initramfs chooses the default for each kernel type and rejects requests
// that would imply silently replacing a distribution-provided image.
func Initramfs(kernel, selection string) (string, error) {
	if kernel == "binary" {
		if selection != "" && selection != "reuse" {
			return "", fmt.Errorf("binary kernels reuse their supplied initramfs. Choose --kernel custom to generate one")
		}
		return "reuse", nil
	}
	switch selection {
	case "", "maize":
		return "maize", nil
	case "dracut", "genkernel":
		return selection, nil
	default:
		return "", fmt.Errorf("choose --initramfs maize, dracut, or genkernel for a custom kernel")
	}
}

// Existing profiles predate table selection and always planned GPT.
func (c Choices) TableType() string {
	if c.Table == "" {
		return "gpt"
	}
	return c.Table
}

func (c Choices) Validate() error {
	if c.Init != "" && c.Init != "openrc" && c.Init != "systemd" {
		return fmt.Errorf("--init expects openrc or systemd")
	}
	if c.Init == "systemd" && c.Session != "console" {
		return fmt.Errorf("choose console for systemd, then plan your desktop with logind after first boot")
	}
	for _, path := range []string{c.Tree, c.WatchLog, c.ReferenceModules, c.Fragment} {
		if strings.IndexFunc(path, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return fmt.Errorf("kernel paths must use printable characters")
		}
	}
	for _, option := range []struct {
		name, value string
		allowed     []string
	}{
		{"kernel", c.Kernel, Kernels}, {"storage", c.Storage, Storage}, {"fs", c.FS, Filesystems},
		{"loader", c.Loader, Loaders}, {"table", c.TableType(), Tables}, {"session", c.Session, Sessions},
	} {
		if !slices.Contains(option.allowed, option.value) {
			return fmt.Errorf("--%s expects %s", option.name, strings.Join(option.allowed, " or "))
		}
	}
	if c.Table == "mbr" && c.Loader == "grub-efi" {
		return fmt.Errorf("choose --table gpt for the GRUB UEFI installer, or use --loader grub-bios or extlinux for legacy BIOS")
	}
	if c.LV != "" && (!c.HasLVM() || !volumeName.MatchString(c.LV)) {
		return fmt.Errorf("use --lv VG/LV with lvm or luks-lvm storage. Start each name with a letter or digit and use letters, digits, '.', '_', '+', or '-'")
	}
	_, err := Initramfs(c.Kernel, c.Initramfs)
	return err
}

type FirstBoot struct {
	Tools        KernelTools   `json:"kernel_tools"`
	Schema       string        `json:"schema"`
	ReadOnly     bool          `json:"read_only"`
	Baseline     string        `json:"baseline"`
	Choices      Choices       `json:"choices"`
	Layers       []string      `json:"root_layers"`
	Boot         []string      `json:"boot_partitions"`
	Use          []string      `json:"package_use"`
	Preview      []string      `json:"preview_argv"`
	Kernel       []string      `json:"kernel_preview_argv"`
	Firmware     []string      `json:"firmware_preview_argv"`
	Checklist    []string      `json:"before_reboot"`
	Later        []string      `json:"after_login"`
	LaterUse     []string      `json:"later_package_use,omitempty"`
	LaterPreview []string      `json:"later_preview_argv,omitempty"`
	Config       string        `json:"kernel_config,omitempty"`
	Checks       []KernelCheck `json:"kernel_checks,omitempty"`
	Blocked      bool          `json:"kernel_blocked"`
}

type KernelCheck struct {
	Symbol string `json:"symbol"`
	Value  string `json:"value"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type KernelConfig struct {
	path   string
	values map[string]string
}

// ReadKernelConfig checks only explicitly selected inputs. Never infer the
// destination configuration from the live installer's running kernel.
func ReadKernelConfig(name string) (KernelConfig, error) {
	data, err := ConfigBytes(name)
	if err != nil {
		return KernelConfig{}, err
	}
	return parseConfig(name, data)
}

func CheckImageKernel(data []byte, init string) error {
	k, err := parseConfig("bundle", data)
	if err != nil {
		return err
	}
	required := []string{"CONFIG_NET", "CONFIG_NETDEVICES", "CONFIG_INET", "CONFIG_PACKET"}
	if init == "systemd" {
		required = append(required, "CONFIG_CGROUPS", "CONFIG_INOTIFY_USER", "CONFIG_TMPFS")
	}
	for _, symbol := range required {
		if k.values[symbol] != "y" {
			return fmt.Errorf("the SSH image needs %s=y in the installed kernel. Check the target network driver too", symbol)
		}
	}
	return nil
}

func parseConfig(name string, data []byte) (KernelConfig, error) {
	scan := bufio.NewScanner(bytes.NewReader(data))
	scan.Buffer(nil, len(data)+1)
	k := KernelConfig{path: name, values: map[string]string{}}
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		symbol, value, found := strings.Cut(line, "=")
		if !found && strings.HasPrefix(line, "# CONFIG_") && strings.HasSuffix(line, " is not set") {
			symbol, value = strings.TrimSuffix(line[2:], " is not set"), "n"
		}
		if !strings.HasPrefix(symbol, "CONFIG_") || (value != "y" && value != "m" && value != "n") {
			continue
		}
		if _, ok := k.values[symbol]; ok {
			return KernelConfig{}, fmt.Errorf("duplicate kernel setting %q", symbol)
		}
		k.values[symbol] = value
	}
	if err := scan.Err(); err != nil {
		return KernelConfig{}, err
	}
	if len(k.values) == 0 {
		return KernelConfig{}, fmt.Errorf("provide a kernel config of at most 8 MiB before and after decompression")
	}
	return k, nil
}

// ConfigBytes reads the full plain or compressed seed, including string
// and numeric settings that are not part of first-boot checks.
func ConfigBytes(name string) ([]byte, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular kernel config")
	}
	const limit = 8 << 20
	raw := &io.LimitedReader{R: f, N: limit + 1}
	buf := bufio.NewReader(raw)
	var source io.Reader = buf
	if header, _ := buf.Peek(2); len(header) == 2 && header[0] == 0x1f && header[1] == 0x8b {
		gz, err := gzip.NewReader(buf)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		source = gz
	}
	data, err := io.ReadAll(io.LimitReader(source, limit+1))
	if err != nil {
		return nil, err
	}
	if raw.N == 0 || len(data) > limit || len(data) == 0 {
		return nil, fmt.Errorf("provide a kernel config of at most 8 MiB before and after decompression")
	}
	return data, nil
}

func preview(atoms ...string) []string {
	return append([]string{"arise", "--pretend", "--update", "--usepkg", "--binpkg-respect-use"}, atoms...)
}

// FirstBootPlan is independent of the live host. A layout describes intent,
// never authority to choose, open, or format a device.
func FirstBootPlan(c Choices, k KernelConfig) (FirstBoot, error) {
	if c.Kernel == "" {
		c.Kernel = Kernels[0]
	}

	if err := c.Validate(); err != nil {
		return FirstBoot{}, err
	}
	if c.Init == "" {
		c.Init = "openrc"
	}
	c.Table = c.TableType()
	c.Initramfs, _ = Initramfs(c.Kernel, c.Initramfs) // Validated above.
	p := FirstBoot{Schema: "awaken.first-boot/v1", ReadOnly: true, Baseline: "amd64 OpenRC stage3", Choices: c,
		Config: k.path, Layers: []string{strings.ToUpper(c.Table) + " data partition"}, Firmware: preview("sys-kernel/linux-firmware")}
	if c.Init == "systemd" {
		p.Baseline = "amd64 systemd stage3"
	}
	crypt := c.Encrypted()
	lvm := c.HasLVM()
	// A driver for a separate boot partition can load from the real
	// root. Drivers needed to mount root must be in the early image.
	const early, late = "check-initramfs", "check-module"
	check := func(symbol, reason, modular string) {
		if k.values == nil {
			return
		}
		value := k.values[symbol]
		if value == "" {
			value = "unknown"
		}
		status := "block"
		switch {
		case value == "y":
			status = "built-in"
		case symbol == "CONFIG_USER_NS":
			status = "review"
		case value == "m" && modular == early && c.Initramfs == "maize":
			reason += ". Build in for Maize or choose another generator and check the image"
			p.Blocked = true
		case value == "m" && modular != "":
			status = modular
		default:
			p.Blocked = true
		}
		p.Checks = append(p.Checks, KernelCheck{symbol, value, status, reason})
	}
	if c.Init == "systemd" {
		check("CONFIG_CGROUPS", "systemd service control groups", "")
		check("CONFIG_INOTIFY_USER", "systemd file monitoring", "")
		check("CONFIG_TMPFS", "systemd runtime filesystems", "")
	}
	check("CONFIG_X86_64", "amd64 kernel", "")
	check("CONFIG_BLK_DEV_INITRD", "load the initramfs", "")
	if c.Table == "mbr" {
		check("CONFIG_MSDOS_PARTITION", "read MBR partitions", "")
	} else {
		check("CONFIG_EFI_PARTITION", "read GPT partitions", "")
	}
	check("CONFIG_DEVTMPFS", "device nodes during early boot", "")
	if c.FS == "ext4" {
		check("CONFIG_EXT4_FS", "mount root and /boot", early)
	} else {
		check("CONFIG_EXT4_FS", "mount /boot from the installed system", late)
	}
	p.Boot = []string{"Separate unencrypted ext4 /boot"}
	switch c.Loader {
	case "grub-efi":
		p.Boot = append(p.Boot, "FAT32 EFI System Partition at /boot/efi")
		p.Use = append(p.Use, "sys-boot/grub grub_platforms_efi-64")
		p.Preview = preview("sys-boot/grub[grub_platforms_efi-64]", "sys-fs/dosfstools")
		check("CONFIG_EFI", "UEFI runtime support", "")
		check("CONFIG_VFAT_FS", "mount the EFI System Partition", late)
	case "grub-bios":
		if c.Table == "mbr" {
			p.Boot = append(p.Boot, "Keep the gap before the first partition at 1 MiB for GRUB's core image. Install GRUB for i386-pc on the whole disk.")
		} else {
			p.Boot = append(p.Boot, "Unformatted BIOS boot partition for GRUB on GPT (bios_grub)")
		}
		p.Use = append(p.Use, "sys-boot/grub grub_platforms_pc")
		p.Preview = preview("sys-boot/grub[grub_platforms_pc]")
	case "extlinux":
		if c.Table == "mbr" {
			p.Boot = append(p.Boot, "Legacy BIOS with mbr.bin. Mark only the primary /boot partition active.")
		} else {
			p.Boot = append(p.Boot, "Legacy BIOS with GPT boot code (gptmbr.bin) and the legacy boot flag on /boot")
		}
		p.Boot = append(p.Boot, "Use non-sparse kernel and initramfs files on /boot. Verify that Extlinux can read both before retiring a working boot entry.")
		p.Use = append(p.Use, "sys-boot/syslinux bios")
		p.Preview = preview("sys-boot/syslinux[bios]")
	}
	p.Preview = append(p.Preview, "sys-fs/e2fsprogs")
	if crypt {
		p.Layers = append(p.Layers, "LUKS2 (AES-XTS)")
		p.Preview = append(p.Preview, "sys-fs/cryptsetup")
		p.Checklist = append(p.Checklist, "Test an unlock from the rescue environment. Keep a protected LUKS header backup off the laptop.")
	}
	if crypt || lvm {
		check("CONFIG_BLK_DEV_DM", "device mapper", early)
	}
	if crypt {
		check("CONFIG_DM_CRYPT", "unlock root", early)
		check("CONFIG_CRYPTO_AES", "AES for encrypted root", early)
		check("CONFIG_CRYPTO_XTS", "XTS for encrypted root", early)
	}
	if lvm {
		vg, lv, _ := strings.Cut(c.Volume(), "/")
		p.Layers = append(p.Layers, "LVM PV", "VG "+vg, "linear LV "+lv)
		p.Use = append(p.Use, "sys-fs/lvm2 lvm")
		p.Preview = append(p.Preview, "sys-fs/lvm2[lvm]")
		p.Checklist = append(p.Checklist, "Check for a conflicting "+vg+" name. Verify activation of "+c.Volume()+" and leave room in the VG for growth.")
	}
	p.Layers = append(p.Layers, c.FS+" /")
	if c.FS != "ext4" {
		p.Preview = append(p.Preview, map[string]string{"xfs": "sys-fs/xfsprogs", "btrfs": "sys-fs/btrfs-progs"}[c.FS])
		check("CONFIG_"+strings.ToUpper(c.FS)+"_FS", "mount root", early)
	}
	if c.Initramfs == "dracut" || c.Initramfs == "genkernel" {
		p.Preview = append(p.Preview, "sys-kernel/"+c.Initramfs)
		p.Checklist = append(p.Checklist, "Run staging where "+c.Initramfs+" and the requested storage tools are installed. Inspect the resulting image before booting.")
	}
	if c.Initramfs == "genkernel" {
		p.Checklist = append(p.Checklist, "Check /usr/bin/test and /sbin/init on the target. Genkernel checks init from inside the mounted root.")
	}
	if c.Kernel == "binary" {
		p.Use = append(p.Use, "sys-kernel/installkernel dracut -ugrd")
		p.Preview = append(p.Preview, "sys-kernel/installkernel[dracut]")
		p.Use = append(p.Use, "sys-kernel/gentoo-kernel-bin initramfs -generic-uki")
		p.Kernel = preview("sys-kernel/gentoo-kernel-bin[initramfs]")
	} else {
		p.Kernel = preview("sys-kernel/gentoo-sources")
		p.Checklist = append(p.Checklist,
			"Sources alone cannot boot. Start from a working distribution config or your own full .config.",
			"Review storage and hardware, resolve Kconfig, and recheck the full result with --kernel-config.",
			"Build the kernel and its modules. Install the modules before generating the matching initramfs. Keep a fallback entry.")
	}
	p.Checklist = append(p.Checklist,
		"Check fstab against filesystem UUIDs. Mount the planned boot filesystems before kernel installation.",
		"Inspect the generated initramfs for the storage controller, root filesystem, and required firmware.")
	if crypt {
		p.Checklist = append(p.Checklist, "Check the initramfs for cryptsetup and the outer LUKS UUID. Test the passphrase prompt and keyboard layout.")
	}
	if lvm {
		p.Checklist = append(p.Checklist, "Check the initramfs for LVM activation before mounting root.")
	}
	p.Checklist = append(p.Checklist,
		"Verify a new "+c.Loader+" entry points to the matching kernel, initramfs, and root. Keep rescue media available.",
		"Verify the hostname, login method, and network settings. Test access before adding a desktop.")
	check("CONFIG_USER_NS", "review sandbox and container needs before choosing a user namespace policy", "")
	p.Later = []string{"Keep the working binary kernel and boot entry. Trial custom kernel changes one at a time."}
	p.kernelTools(crypt, lvm)
	if c.Kernel == "custom" {
		p.Later = []string{"Test networking, storage, and removable devices before trimming drivers. Keep rescue media and a known-good boot entry."}
	}
	if c.Session != "console" {
		atom := "x11-base/xorg-server[xorg,elogind]"
		p.LaterUse = []string{"x11-base/xorg-server xorg", "media-libs/libglvnd X"}
		if c.Session == "x-no-elogind" {
			atom = "x11-base/xorg-server[xorg,-elogind,-systemd]"
			p.LaterUse[0] += " -elogind -systemd"
			p.Later = append(p.Later, "Check the full plan for other elogind consumers. Verify GPU and input access as the login user before enabling a display manager.")
		} else {
			p.LaterUse[0] += " elogind"
			p.LaterUse = append(p.LaterUse, "sys-auth/pambase elogind")
		}
		p.LaterPreview = preview(atom, "x11-apps/xinit")
	}
	return p, nil
}
