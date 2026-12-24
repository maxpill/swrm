#!/bin/sh
# Runs the binary of the @maxpill/swrm-* package that npm picked for this machine.
self=$0
while [ -L "$self" ]; do
  link=$(readlink "$self")
  case $link in
    /*) self=$link ;;
    *) self=${self%/*}/$link ;;
  esac
done
root=${self%/*}/..
for dir in "$root/node_modules" "$root/.."; do
  for bin in "$dir"/@maxpill/swrm-*/bin/swrm; do
    [ -x "$bin" ] && exec "$bin" "$@"
  done
done
echo "swrm: the package for this platform is missing; reinstall swrm with optional dependencies allowed" >&2
exit 1
