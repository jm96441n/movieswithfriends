# Shared libraries Playwright's Chromium needs on NixOS, see README.md.
with import <nixpkgs> { };
symlinkJoin {
  name = "playwright-chromium-libs";
  paths = map lib.getLib [
    glib nss nspr dbus atk at-spi2-atk at-spi2-core cups libdrm libgbm expat
    alsa-lib libxkbcommon pango cairo systemd gtk3
    xorg.libX11 xorg.libXcomposite xorg.libXdamage xorg.libXext xorg.libXfixes
    xorg.libXrandr xorg.libxcb
  ];
}
