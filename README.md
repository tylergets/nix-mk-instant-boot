# nix-mk-instant-boot

`mkInstantBoot` is a Nix function that packages a running terminal program
as an executable. At build time, [Firecracker](https://firecracker-microvm.github.io/)
boots Linux, starts the program, waits for its prompt, and saves RAM and VM
state. Each launch resumes a private copy of that process.

## Try it

Use x86-64 Linux with Nix flakes enabled and read/write access to `/dev/kvm`.
The Nix builder also needs the `kvm` system feature (`nix config show system-features`).

```sh
gh repo clone tylergets/nix-mk-instant-boot
cd nix-mk-instant-boot
nix run .#shell      # BusyBox shell; type exit to close it
nix run .#opencode   # OpenCode TUI; Ctrl+C to quit
```

The first build captures the snapshot. To skip Nix evaluation on subsequent
launches, run the built executable directly:

```sh
nix build .#opencode
./result/bin/opencode-vm
```

The guest runs as UID 1000 in an empty `/workspace`. It has loopback only,
no host mounts, and no inherited host credentials. The OpenCode example opens
the UI offline; it cannot contact model providers or edit your host project.
Closing the VM discards its changes.

## Distribute one executable

```sh
nix build .#opencode-bundle -o result-bundle
cp result-bundle/bin/opencode-vm /path/to/destination/
```

The bundle contains the static launcher, Firecracker, and the full snapshot.
It runs without Nix on compatible x86-64 Linux/KVM hosts. The first run
unpacks it into `${XDG_CACHE_HOME:-$HOME/.cache}/instant-boot/`. Later runs
map that memory file directly. Allow space for the configured guest RAM
plus Firecracker on an executable filesystem. The regular Nix build maps
the snapshot directly from the store, with no unpack step.

Firecracker snapshots depend on CPU features and host KVM support. Build on
the target machine or test on matching hardware before distributing. A live
snapshot includes clocks, randomness, and application state, so its bytes
can differ across builds. Keep secrets out of the build and snapshot.

## Package another program

This `flake.nix` captures a Python REPL at its first prompt. The input uses
GitHub SSH access and the same pinned nixpkgs as `mkInstantBoot`.

```nix
{
  inputs.instantBoot.url = "git+ssh://git@github.com/tylergets/nix-mk-instant-boot.git";
  inputs.nixpkgs.follows = "instantBoot/nixpkgs";

  outputs = { nixpkgs, instantBoot, ... }:
    let
      pkgs = nixpkgs.legacyPackages.x86_64-linux;
      mkInstantBoot = instantBoot.lib.mkInstantBoot pkgs;
    in {
      packages.x86_64-linux.repl = mkInstantBoot {
        package = pkgs.python3;
        executable = "${pkgs.python3}/bin/python3";
        name = "instant-python";
        args = [ "-q" ];
        readyText = ">>> ";
      };
    };
}
```

```sh
nix run .#repl
nix build .#repl.bundle
./result/bin/instant-python
```

## Function reference

`instantBoot.lib.mkInstantBoot pkgs` returns a function that takes the
options below. The resulting package exposes `.snapshot` and `.bundle`
attributes for the raw Firecracker files and the standalone executable.

| Option | Default | Meaning |
| --- | --- | --- |
| `package` | required | Guest package and its runtime closure |
| `executable` | `lib.getExe package` | Guest executable path |
| `name` | `<package>-vm` | Launcher name |
| `args`, `env` | `[]`, `{}` | Arguments and environment set before capture |
| `extraPackages` | `[]` | Additional packages on the guest `PATH` |
| `readyText` | `null` | Literal terminal output to wait for |
| `warmupMs` | `0` with a marker, otherwise `500` | Delay after the marker or startup |
| `timeoutSeconds` | `60` | Guest startup deadline |
| `memoryMiB`, `vcpus` | `1024`, `1` | VM resources; the unpacked closure lives in guest RAM |

Choose a program that stays running and a marker that indicates it is ready
for input. Arguments are fixed at capture time. The guest saves up to 4 MiB
of startup output and replays it on attach. A fresh vsock connection carries
terminal input, output, resize events, and the program's exit status.

## Testing

`nix flake check` captures a live process and restores it through both
packaging modes. It checks that the pre-capture identifier survives,
workspace writes stay private, and the launcher returns the guest exit code.
