#!/usr/bin/env bash
set -euo pipefail
source ./env
s=$1; export DATA_DB=$2
profiles=ordinary,wide,multi,sparse,hot,deep,overflow,stale,mixed
dest=raw/$s
mkdir -p "$dest"
probe(){
 local version=$1 bin=B
 if [[ $version = A ]]; then bin=A; fi
 shift
 ./probe$bin "$version" "$s" "$@"
}
probe B manifest > "$dest/requests.jsonl"
probe A manifest > "$dest/requests-A.jsonl"
cmp "$dest/requests-A.jsonl" "$dest/requests.jsonl"
for v in A B; do
 probe "$v" index >>"$dest/writes.jsonl"
done
for mode in normal partial; do
 if [[ $mode = partial ]]; then probe B damage; fi
 for v in A B C; do
  probe "$v" check > "$dest/check-$mode-$v.jsonl"
  probe "$v" "$mode" plans > "$dest/plan-$mode-$v.jsonl"
 done
 for round in 1 2 3; do
  case "$round" in 1) order="A B C";;2) order="B C A";;3) order="C A B";;esac
  for v in $order; do
   echo "$(date +%T) $s $mode $round $v"
   setnames=$profiles
   if [[ $mode = partial && $round != 1 ]]; then setnames=mixed; fi
   probe "$v" "$mode" 8 "${COUNT:-128}" "$round" "$setnames" >"$dest/m-$mode-$round-$v.jsonl"
  done
 done
 if [[ $mode = normal && $DATA_DB = 4 ]]; then
  for v in A B C; do
   probe "$v" normal 64 512 4 mixed > "$dest/m-pressure-$v.jsonl"
  done
 fi
done
