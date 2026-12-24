#!/bin/sh
# Copies the Sutra UI web components into the binary's static files.
#   tool/vendor-sutra.sh [path to the sutra_ui repository]
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
from=${1:-$here/../sutra_ui}
to=$here/internal/web/static/sutra
cp "$from"/webcomponents/src/*.js "$from"/webcomponents/src/*.css "$to/src/"
cp "$from"/webcomponents/fonts/IBMPlexSans.ttf "$from"/webcomponents/fonts/IBMPlexMono-Regular.ttf \
   "$from"/webcomponents/fonts/OFL-IBMPlex.txt "$to/fonts/"
cp "$from"/LICENSE "$to/LICENSE"
git -C "$from" rev-parse HEAD >"$to/VERSION"
