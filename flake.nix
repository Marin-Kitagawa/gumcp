{
  description = "gumcp - a beautiful, resumable cp replacement built with Charm's gum and Bubble Tea";

  inputs.nixpkgs.url = "github:nixos/nixpkgs/nixpkgs-unstable";

  outputs = {nixpkgs, ...}: let
    systems = [
      "x86_64-linux"
      "aarch64-linux"
      "x86_64-darwin"
      "aarch64-darwin"
    ];
    forAllSystems = f:
      nixpkgs.lib.genAttrs systems (system: f (import nixpkgs {inherit system;}));
  in {
    packages = forAllSystems (pkgs: let
      gumcp = pkgs.callPackage ./nix/package.nix {};
    in {
      default = gumcp;
      inherit gumcp;
    });

    apps = forAllSystems (pkgs: let
      gumcp = pkgs.callPackage ./nix/package.nix {};
    in {
      default = {
        type = "app";
        program = "${gumcp}/bin/gumcp";
      };
    });

    overlays.default = final: _: {
      gumcp = final.callPackage ./nix/package.nix {};
    };

    devShells = forAllSystems (pkgs: {
      default = pkgs.mkShell {
        packages = with pkgs; [
          go
          gopls
        ];
      };
    });

    formatter = forAllSystems (pkgs: pkgs.alejandra);
  };
}
