{
  description = "Minimal Sonos control CLI";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      supportedSystems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = nixpkgs.lib.genAttrs supportedSystems;
    in
    {
      packages = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          sonoplay = pkgs.buildGoModule {
            pname = "sonoplay";
            version = self.shortRev or self.dirtyShortRev or "dev";
            src = ./.;
            subPackages = [ "cmd/sonoplay" ];
            vendorHash = "sha256-sJn4yiUb227dGjpFF6dw/oXOLQ/2mdSikqymhkDchSM=";

            env.CGO_ENABLED = 0;
            ldflags = [ "-s" "-w" ];

            meta = with pkgs.lib; {
              description = "Minimal Sonos control CLI";
              homepage = "https://github.com/presto8/sonoplay";
              license = licenses.mit;
              mainProgram = "sonoplay";
            };
          };

          default = self.packages.${system}.sonoplay;
        });

      apps = forAllSystems (system: {
        default = {
          type = "app";
          program = "${self.packages.${system}.sonoplay}/bin/sonoplay";
          meta.description = "Minimal Sonos control CLI";
        };
      });

      devShells = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShell {
            packages = with pkgs; [
              go
              git
            ];
          };
        });
    };
}
