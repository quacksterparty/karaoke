{ pkgs, ... }:
let
  inherit (pkgs) lib;

  pnpm = pkgs.pnpm_11;

  frontend = pkgs.stdenv.mkDerivation (finalAttrs: {
    pname = "quackster-karaoke-frontend";
    version = "0-unstable";
    strictDeps = true;
    src = lib.fileset.toSource {
      root = ../../frontend;
      fileset = lib.fileset.unions [
        ../../frontend/src
        ../../frontend/index.html
        ../../frontend/package.json
        ../../frontend/pnpm-lock.yaml
        ../../frontend/tsconfig.json
        ../../frontend/vite.config.ts
      ];
    };
    nativeBuildInputs = [
      pkgs.nodejs_24
      pnpm
      pkgs.pnpmConfigHook
      pkgs.pnpmBuildHook
    ];
    pnpmDeps = pkgs.fetchPnpmDeps {
      inherit (finalAttrs) pname version src;
      inherit pnpm;
      fetcherVersion = 5;
      hash = "sha256-uSpEYEa2buMr+9TXC9xIBlzUgckg8EKDF7+mDU5bJDo=";
    };
    pnpmBuildFlags = [
      "--outDir"
      "dist"
    ];

    installPhase = ''
      runHook preInstall
      mkdir -p "$out"
      cp -r dist/. "$out/"
      runHook postInstall
    '';
  });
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
    license = lib.licenses.eupl12;
    mainProgram = "quackster-karaoke";
  };
}
