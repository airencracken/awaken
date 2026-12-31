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

Extend the review to package selection and first-boot readiness. Use [gentooling](https://github.com/airencracken/gentooling)
for shared checks, [Arise](https://airencracken.github.io/arise/) for packages
and recovery, and [Maize](https://github.com/airencracken/maize) for the
kernel, initramfs, and boot rehearsal.

Run `make check` for formatting, vet, and race tests in both builds.
Open [the site source](site/index.html) in a browser for example layouts.

## License

[GNU GPL version 3 only](LICENSE). The bundled Inter font uses the
[SIL Open Font License](site/Inter-LICENSE.txt).
