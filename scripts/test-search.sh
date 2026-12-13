#!/usr/bin/env bash
# Create actual, disposable lesson clips from the versioned source text.
set -euo pipefail
cd "$(dirname "$0")/.."
workspace=$(mktemp -d)
trap 'rm -rf "$workspace"' EXIT
export GCFEED_SEARCH_WEB="$workspace"
export FIREFOX_PATH="${FIREFOX_PATH:-$(command -v firefox)}"
font=$(fc-match -f '%{file}' 'Noto Sans CJK SC')
mkdir "$workspace/uploads"
while IFS=$'\t' read -r id title description; do
  base="$workspace/uploads/$id"
  ffmpeg -nostdin -loglevel error -f lavfi -i "color=c=0x141c30:s=960x540:r=10:d=5" \
    -vf "drawtext=fontfile=$font:text='GCFeed   /   $id':fontsize=24:fontcolor=0x95b5ff:x=54:y=50,drawtext=fontfile=$font:text='$title':fontsize=42:fontcolor=white:x=54:y=196,drawtext=fontfile=$font:text='$description':fontsize=23:fontcolor=white:x=54:y=286:enable='gte(t,0.6)',drawbox=x=0:y=528:w=960:h=12:color=0x95b5ff:t=fill:enable='gte(t,4)'" \
    -c:v libvpx -threads 2 -deadline realtime "$base.webm"
  ffmpeg -nostdin -loglevel error -i "$base.webm" -frames:v 1 "$base.jpg"
done < docs/benchmarks/search/videos.tsv
(cd apps/web && npm ci --replace-registry-host=always --no-audit --no-fund && npm run build)
cp scripts/search-web.mjs "$workspace/"
npm install --prefix "$workspace" --ignore-scripts --no-audit --no-fund puppeteer-core@26.1.0
bash scripts/test-following.sh -p 1 -v -run 'TestSearch|TestParse$'
