#!/bin/bash
# Writes THIRD-PARTY-LICENSES.txt: the licence of everything built into Rah on either system. Run it after go.mod changed.
set -e
cd "$(dirname "$0")/.."
list() { GOOS=$1 CGO_ENABLED=1 go list -deps -tags production -f '{{with .Module}}{{if .Version}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' .; }
part() { printf '\n\n%s\n%s\n%s\n\n' "$(printf '=%.0s' {1..100})" "$1" "$(printf '=%.0s' {1..100})"; }
{
  echo "Rah is built with the software below. The source of each Go module is at the address and version named above its"
  echo "licence; https://proxy.golang.org also keeps a copy of every one. None of them was changed."
  { list darwin; list windows; } | sort -u | while read -r path version dir; do
    texts=$(find "$dir" -maxdepth 1 -type f \( -iname 'licen[sc]e*' -o -iname 'copying*' -o -iname 'notice*' \) | sort)
    [ -n "$texts" ] || { echo "no licence found for $path" >&2; exit 1; }
    part "$path $version"
    while read -r f; do cat "$f"; echo; done <<< "$texts"
  done
  part "Go, its runtime and standard library (https://go.dev)"
  cat "$(go env GOROOT)/LICENSE"
  part "qrcode-generator 1.4.4, ui/qrcode.js (https://github.com/kazuhikoarase/qrcode-generator)"
  echo "Copyright (c) 2009 Kazuhiko Arase"
  echo
  sed -n '/^Permission is hereby/,$p' LICENSE
  part "circle-flags, ui/flags (https://github.com/HatScripts/circle-flags)"
  echo "Copyright (c) 2026 HatScripts"
  echo
  sed -n '/^Permission is hereby/,$p' LICENSE
  part "Which address belongs to which operator, engine/iran.tsv"
  echo "From https://iptoasn.com, public domain (PDDL v1.0)."
} > THIRD-PARTY-LICENSES.txt.new
mv THIRD-PARTY-LICENSES.txt.new THIRD-PARTY-LICENSES.txt
grep -c '^=\{100\}$' THIRD-PARTY-LICENSES.txt | awk '{print $1/2 " parts"}'
