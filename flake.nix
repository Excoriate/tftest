{
  description = "Optional tools for contributors with Go and Just on PATH";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  # The last nixpkgs line supporting Intel Macs. Use host Go tooling there.
  inputs.intelMac.url = "github:NixOS/nixpkgs/nixpkgs-26.05-darwin";

  outputs = { nixpkgs, intelMac, ... }: {
    devShells = nixpkgs.lib.genAttrs
      [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ]
      (system:
        let
          intel = system == "x86_64-darwin";
          pkgs = (if intel then intelMac else nixpkgs).legacyPackages.${system};
          shell = pkgs.mkShellNoCC {
            # Do not shadow the caller's Just and Go with older nixpkgs versions.
            packages = with pkgs; [ jq git ] ++ lib.optionals (!intel) [ golangci-lint pre-commit ];
          };
        in { default = shell; ci = shell; });
  };
}
