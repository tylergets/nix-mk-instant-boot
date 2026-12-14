{ pkgs, mkInstantBoot }:
let
  probe = mkInstantBoot {
    package = pkgs.writeShellScriptBin "probe" ''
      set -eu
      # A cold boot would generate a different value for every invocation.
      id=$(cat /proc/sys/kernel/random/uuid)
      echo "ready:$id"
      read -r input
      test "$(id -u)" = 1000
      test ! -e marker
      echo "$input" > marker
      echo "$id:$(cat marker)"
      exit 17
    '';
    memoryMiB = 512;
    readyText = "ready:";
  };
in
pkgs.runCommand "instant-boot-restore" { requiredSystemFeatures = [ "kvm" ]; } ''
  export XDG_CACHE_HOME="$PWD/cache"
  cp ${pkgs.lib.getExe probe.bundle} ./standalone

  run() {
    local status=0
    timeout 30 "$1" <<< "$2" > log || status=$?
    cat log
    test "$status" = 17
    tr -d '\r' < log > output
  }

  run ${pkgs.lib.getExe probe} first
  id=$(sed -n 's/^ready://p' output)
  test -n "$id"
  grep -Fx "$id:first" output
  run ./standalone second
  grep -Fx "$id:second" output
  run ./standalone third
  grep -Fx "$id:third" output
  touch "$out"
''
