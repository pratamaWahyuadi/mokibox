#!/bin/bash
# Add/remove LOCAL /etc/hosts entries so the demo domains resolve to this
# machine instead of the production VPS. Run with sudo:
#   sudo bash scripts/local/hosts.sh add
#   sudo bash scripts/local/hosts.sh remove
set -euo pipefail
MARK="# mokibox-local-demo"
DOMAINS="api.mokibox.my.id auth.mokibox.my.id chat.mokibox.my.id live.mokibox.my.id minio.mokibox.my.id"
case "${1:-add}" in
  add)
    cp /etc/hosts "/etc/hosts.mokibox-backup-$(date +%s)"
    sed -i "/$MARK/d" /etc/hosts
    for d in $DOMAINS; do
      echo "127.0.0.1 $d $MARK" >> /etc/hosts
      echo "::1 $d $MARK" >> /etc/hosts
    done
    echo "Added local entries. Backup saved. Verify: getent hosts api.mokibox.my.id"
    ;;
  remove)
    sed -i "/$MARK/d" /etc/hosts
    echo "Removed local entries."
    ;;
  *) echo "usage: $0 [add|remove]"; exit 1;;
esac
