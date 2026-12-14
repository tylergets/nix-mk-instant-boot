pkgs:
{
  package,
  name ? "${pkgs.lib.getName package}-vm",
  executable ? pkgs.lib.getExe package,
  args ? [ ],
  env ? { },
  extraPackages ? [ ],
  memoryMiB ? 1024,
  vcpus ? 1,
  readyText ? null,
  warmupMs ? if readyText == null then 500 else 0,
  timeoutSeconds ? 60,
}:
let
  inherit (pkgs) lib linux python3Minimal;
  # Use the same static upstream binary for capture, Nix runs and export.
  firecracker =
    pkgs.runCommand "firecracker-static-1.18.0"
      {
        src = pkgs.fetchurl {
          url = "https://github.com/firecracker-microvm/firecracker/releases/download/v1.18.0/firecracker-v1.18.0-x86_64.tgz";
          hash = "sha256-GsjuyGbdXuoU7+z2Mj4isj7qJAVFRTOKWzS8W8pmI80=";
        };
      }
      ''
        mkdir "$out"
        tar -xf "$src" --strip-components=1 -C "$out" release-v1.18.0-x86_64/{firecracker-v1.18.0-x86_64,LICENSE,NOTICE,THIRD-PARTY}
        mv "$out/firecracker-v1.18.0-x86_64" "$out/firecracker"
      '';
  launcher = pkgs.buildGoModule {
    name = "instant-boot";
    src = ./launcher;
    vendorHash = "sha256-ctK4o9Kf2qlxXvmMKzuFQWiMSrgwNub2lmVbvYH4/hE=";
    env.CGO_ENABLED = 0;
    ldflags = [
      "-s"
      "-w"
    ];
    postBuild = ''
      go build -o "$GOPATH/bin/capture" -ldflags "-s -w -X main.captureBinary=${firecracker}/firecracker" .
    '';
  };
  busybox = pkgs.pkgsStatic.busybox;
  config = pkgs.writeText "guest.json" (
    builtins.toJSON {
      argv = [ executable ] ++ args;
      inherit readyText warmupMs;
      env = {
        PATH = lib.makeBinPath (extraPackages ++ [ package ]) + ":/bin";
        HOME = "/home/user";
        USER = "user";
        TERM = "xterm-256color";
        COLORTERM = "truecolor";
        LANG = "C.UTF-8";
        SHELL = "/bin/sh";
      }
      // env;
    }
  );
  closure = pkgs.closureInfo {
    rootPaths = [
      config
      python3Minimal
      busybox
      package
    ]
    ++ extraPackages;
  };
  kernel = pkgs.runCommand "instant-boot-vmlinux" { } ''
    ${pkgs.linux-scripts}/bin/extract-vmlinux ${linux}/bzImage > "$out"
  '';
  machine = pkgs.writeText "firecracker.json" (
    builtins.toJSON {
      boot-source = {
        kernel_image_path = "${kernel}";
        initrd_path = "initrd";
        boot_args = "console=ttyS0 reboot=k panic=1 quiet";
      };
      machine-config = {
        mem_size_mib = memoryMiB;
        vcpu_count = vcpus;
      };
      drives = [ ];
      vsock = {
        guest_cid = 3;
        uds_path = "guest.sock";
      };
      entropy = { };
    }
  );
  modules = pkgs.makeModulesClosure {
    kernel = linux.modules;
    firmware = pkgs.runCommand "empty-firmware" { } "mkdir $out";
    rootModules = [
      "virtio_pci"
      "vmw_vsock_virtio_transport"
      "virtio_rng"
      "vmgenid"
    ];
  };
  init = pkgs.writeScript "instant-init" ''
    #!/bin/sh
    set -eu
    export PATH=/bin
    mount -t proc proc /proc
    mount -t sysfs sysfs /sys
    mount -t devtmpfs devtmpfs /dev
    mkdir -p /dev/pts /dev/shm
    mount -t devpts devpts /dev/pts
    mount -t tmpfs tmpfs /dev/shm
    for module in /modules/*; do insmod "$module"; done
    ip link set lo up
    chmod 1777 /tmp /dev/shm
    chown 1000:1000 /home/user /workspace
    exec ${python3Minimal}/bin/python3 -I -B /guest.py
  '';
  snapshot =
    pkgs.runCommand "${name}-snapshot"
      {
        requiredSystemFeatures = [ "kvm" ];
        preferLocalBuild = true;
        allowSubstitutes = false;
        # All guest store paths in RAM already live in the initramfs.
        __structuredAttrs = true;
        unsafeDiscardReferences.out = true;
        nativeBuildInputs = [
          pkgs.cpio
          pkgs.xz
          pkgs.zstd
        ];
      }
      ''
        mkdir -p root/{dev,proc,sys,etc,modules,nix/store,tmp,home/user,workspace}
        while read -r path; do cp -a "$path" root/nix/store/; done < ${closure}/store-paths
        ln -s ${busybox}/bin root/bin
        cp ${init} root/init
        cp ${config} root/guest.json
        cp ${./guest.py} root/guest.py
        echo 'root:x:0:0:root:/root:/bin/sh' > root/etc/passwd
        echo 'user:x:1000:1000:user:/home/user:/bin/sh' >> root/etc/passwd
        printf 'root:x:0:\nuser:x:1000:\n' > root/etc/group
        echo '127.0.0.1 localhost' > root/etc/hosts
        i=0
        while read -r module; do
          i=$((i + 1))
          xz -dc "$module" > "root/modules/$(printf '%03d' "$i").ko"
        done < ${modules}/insmod-list
        (cd root && find . -print0 | cpio --null -o -H newc --owner=0:0) | zstd -1 > initrd
        mkdir "$out"
        sed "s|\"initrd\"|\"$PWD/initrd\"|" ${machine} > machine.json
        ${launcher}/bin/capture "$out" "$PWD/machine.json" ${toString timeoutSeconds}
      '';
  bundle =
    pkgs.runCommand "${name}-bundle"
      {
        meta.mainProgram = name;
        nativeBuildInputs = [ pkgs.zip ];
        __structuredAttrs = true;
        unsafeDiscardReferences.out = true;
      }
      ''
        mkdir -p "$out/bin"
        ln -s ${snapshot}/{state,memory} ${firecracker}/* .
        sha256sum state memory firecracker | sha256sum | cut -d' ' -f1 | \
          zip -q -1 -z payload.zip state memory firecracker LICENSE NOTICE THIRD-PARTY
        cat ${launcher}/bin/instant-boot payload.zip > "$out/bin/${name}"
        chmod +x "$out/bin/${name}"
      '';
in
assert pkgs.stdenv.hostPlatform.system == "x86_64-linux";
assert builtins.match "[a-zA-Z0-9][a-zA-Z0-9._+-]*" name != null;
assert builtins.all (n: builtins.isInt n && n > 0) [
  memoryMiB
  vcpus
  timeoutSeconds
];
assert builtins.isInt warmupMs && warmupMs >= 0;
pkgs.runCommand name
  {
    meta.mainProgram = name;
    passthru = { inherit snapshot bundle; };
  }
  ''
    install -Dm755 ${launcher}/bin/instant-boot "$out/bin/${name}"
    mkdir -p "$out/libexec/instant-boot"
    ln -s ${snapshot}/{state,memory} ${firecracker}/firecracker "$out/libexec/instant-boot/"
  ''
