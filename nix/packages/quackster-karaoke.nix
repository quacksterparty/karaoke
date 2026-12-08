{ pkgs, ... }:
let
  inherit (pkgs) lib;

  frontend = pkgs.buildNpmPackage {
    pname = "quackster-karaoke-frontend";
    version = "0-unstable";
    nodejs = pkgs.nodejs_24;
    src = lib.fileset.toSource {
      root = ../../frontend;
      fileset = lib.fileset.unions [
        ../../frontend/src
        ../../frontend/index.html
        ../../frontend/package.json
        ../../frontend/package-lock.json
        ../../frontend/tsconfig.json
        ../../frontend/vite.config.ts
      ];
    };
    npmDepsHash = "sha256-qShAXEUcpYN80uwl3DkRujUoEtfu7PAAW+AT6/8gKG8=";
    npmBuildFlags = [
      "--"
      "--outDir"
      "dist"
    ];

    installPhase = ''
      runHook preInstall
      mkdir -p "$out"
      cp -r dist/. "$out/"
      runHook postInstall
    '';
  };
in
pkgs.buildGoModule {
  pname = "quackster-karaoke";
  version = "0-unstable";
  src = lib.fileset.toSource {
    root = ../../.;
    fileset = lib.fileset.unions [
      ../../cmd
      ../../internal
      ../../go.mod
      ../../go.sum
    ];
  };
  goSum = ../../go.sum;
  vendorHash = "sha256-L0q75pdgYNacCRVf7IC56EJp1Yo+xAcL2/3pKG9tWmw=";
  subPackages = [ "cmd/quackster" ];
  env.CGO_ENABLED = "0";

  # Only the final Go build needs Vite output, not the vendoring derivation.
  postConfigure = ''
    cp -r ${frontend}/. internal/web/appstatic/
  '';

  postInstall = ''
    mv "$out/bin/quackster" "$out/bin/quackster-karaoke"
  '';

  meta = {
    description = "Private karaoke room with a guest queue and lyric stage";
    mainProgram = "quackster-karaoke";
  };
}
