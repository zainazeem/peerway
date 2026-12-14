#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
case "${1:-}" in
  --user)
    root=$HOME/.local/opt/peerway
    prefix=$HOME/.local/bin
    units=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
    unit=peerway-user.service
    set -- --user
    ;;
  --system)
    test "$(id -u)" = 0 || { echo 'Use root for --system' >&2; exit 1; }
    root=/opt/peerway
    prefix=/usr/local/bin
    units=/etc/systemd/system
    unit=peerway.service
    getent group peerway >/dev/null || groupadd --system peerway
    id peerway >/dev/null 2>&1 || useradd --system --gid peerway --home-dir /var/lib/peerway --no-create-home --shell /usr/sbin/nologin peerway
    set --
    ;;
  *) echo 'Usage: install.sh --user | --system' >&2; exit 1;;
esac
for cmd in peerway peerwayd; do
  if [ -e "$prefix/$cmd" ] || [ -L "$prefix/$cmd" ]; then
    test "$(readlink "$prefix/$cmd")" = "$root/bin/$cmd" || { echo "Refusing to replace $prefix/$cmd" >&2; exit 1; }
  fi
done
if [ -e "$root" ] || [ -e "$units/peerway.service" ]; then
  echo 'Already installed. Stop the service and move the previous install and unit aside before upgrading.' >&2
  exit 1
fi
install -d "$root" "$prefix" "$units"
cp -R bin lib LICENSE THIRD_PARTY_NOTICES.txt config.toml.example "$root/"
for cmd in peerway peerwayd; do ln -sf "$root/bin/$cmd" "$prefix/$cmd"; done
install -m 644 "systemd/$unit" "$units/peerway.service"
systemctl "$@" daemon-reload
systemctl "$@" start peerway.service
echo 'Started peerway.service. Enable it separately for automatic startup.'
