#!/bin/sh
# /opt/etc/ndm/netfilter.d/50-rtk.sh — NDMS вызывает при перезаписи таблиц
# netfilter, переменные $type (iptables|ip6tables) и $table (filter|nat|mangle).
# Хуки выполняются в общей очереди с таймаутом ~24 c: быстро и идемпотентно.
[ "$type" = "iptables" ] || exit 0
[ "$table" = "filter" ] || exit 0
[ -s /opt/etc/rtk/remote.json ] || exit 0
/opt/bin/rtk remote fw-apply >/dev/null 2>&1
exit 0
