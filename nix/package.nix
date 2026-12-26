{
  lib,
  buildGoModule,
}: let
  version = lib.strings.trim (builtins.readFile ../VERSION);
in
  buildGoModule rec {
    pname = "gumcp";
    inherit version;

    src = lib.cleanSource ../.;

    # Dependencies are vendored in ./vendor, so no hardcoded vendor hash is needed.
    vendorHash = null;

    ldflags = [
      "-s"
      "-w"
      "-X"
      "main.version=${version}"
    ];

    meta = {
      description = "Beautiful resumable cp replacement built with Charm's gum and Bubble Tea";
      homepage = "https://github.com/Marin-Kitagawa/gumcp";
      license = lib.licenses.mit;
      mainProgram = "gumcp";
      platforms = lib.platforms.linux ++ lib.platforms.darwin;
    };
  }
