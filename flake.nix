{
  description = "Package a running terminal program as a Firecracker snapshot";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
      mkInstantBoot = self.lib.mkInstantBoot pkgs;
    in
    {
      lib.mkInstantBoot = import ./mkInstantBoot.nix;

      packages.${system} = rec {
        default = opencode;
        opencode-bundle = opencode.bundle;
        opencode = mkInstantBoot {
          package = pkgs.opencode;
          memoryMiB = 1536;
          vcpus = 2;
          env = {
            OPENCODE_DISABLE_AUTOUPDATE = "1";
            OPENCODE_DISABLE_MODELS_FETCH = "1";
          };
          readyText = "/workspace";
          warmupMs = 500;
        };

        shell = mkInstantBoot {
          package = pkgs.pkgsStatic.busybox;
          executable = "${pkgs.pkgsStatic.busybox}/bin/sh";
          name = "instant-shell";
          memoryMiB = 512;
          env.PS1 = "vm> ";
          readyText = "vm> ";
        };
      };

      checks.${system}.restore = import ./check.nix { inherit pkgs mkInstantBoot; };
      formatter.${system} = pkgs.nixfmt;
    };
}
