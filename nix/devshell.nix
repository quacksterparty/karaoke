{ pkgs, inputs, ... }:
let
  # The same wrapper `nix fmt` runs, so formatting inside the shell and in CI
  # cannot disagree.
  treefmt = import ./formatter.nix { inherit inputs pkgs; };
in
pkgs.mkShell {
  nativeBuildInputs = with pkgs; [
    go
    gopls
    templ
    sqlc
    golangci-lint
    nodejs_24
    typescript
    tygo
    just
    git
    treefmt
    air
  ];

  # modernc.org/sqlite is pure Go and this toolchain has no gcc.
  CGO_ENABLED = "0";
  # The pinned toolchain is the only one allowed: a go.mod that outruns it must
  # fail loudly instead of downloading a toolchain the sandbox cannot have.
  GOTOOLCHAIN = "local";
}
