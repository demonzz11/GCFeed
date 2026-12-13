#!/usr/bin/env bash
# Linux, cgroup v2 with systemd Docker driver. Only disposable local instances.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(git -C "$here" rev-parse --show-toplevel)
small=${SMALL:-40000}
large=${LARGE:-300000}
authors=${AUTHORS:-1600}
noise1=${NOISE1:-20000}
noise2=${NOISE2:-240000}
export COUNT=${COUNT:-128}
for x in "$small" "$large" "$authors" "$noise1" "$noise2" "$COUNT"; do
 [[ $x =~ ^[1-9][0-9]{0,6}$ ]] || exit 2
done
((small>=40000 && large>small && large<=1000000 && authors>=900 && authors<=2000 && COUNT%32==0 && COUNT<=4096 && noise2>noise1 && noise2<=1000000)) || exit 2
work=$(mktemp -d "${TMPDIR:-/tmp}/following-benchmark.XXXXXXXX")
echo "Results directory $work"
cd "$work"
mysql_id=
redis_id=
cleanup_benchmark(){
 for id in "$mysql_id" "$redis_id"; do
  if [[ -n "$id" ]]; then
   docker stop "$id" >/dev/null || true
   docker container rm --volumes "$id" >/dev/null || true
  fi
 done
 if [[ -f "$work/env" ]]; then unlink "$work/env"; fi
}
trap cleanup_benchmark EXIT
git -C "$root" archive 8cf995c apps/api | tar -x
mv apps/api A
cp -a "$root/apps/api" B
mkdir -p raw
for v in A B; do
 cp -r "$here/probe" "$v/"
 (cd "$v"; go build -o "../probe$v" ./probe)
done
cp -r "$here/fixture" B/
(cd B; go build -o ../seed ./fixture)
pw=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
redis_id=$(docker run -d -p 127.0.0.1::6379 --memory=768m redis:7.4-alpine redis-server --save "" --appendonly no)
mysql_id=$(docker run -d -p 127.0.0.1::3306 --memory=2500m -e MYSQL_ROOT_PASSWORD="$pw" -e MYSQL_DATABASE=bench mysql:8.4 --innodb-buffer-pool-size=1073741824 --innodb-flush-log-at-trx-commit=2)
cat >env <<EOT
export MY="root:$pw@tcp($(docker port "$mysql_id" 3306/tcp))/bench?charset=utf8mb4&parseTime=true&loc=UTC"
export RD="$(docker port "$redis_id" 6379/tcp)"
export MC="/sys/fs/cgroup/system.slice/docker-$mysql_id.scope"
export RC="/sys/fs/cgroup/system.slice/docker-$redis_id.scope"
export mysql_id=$mysql_id redis_id=$redis_id TZ=UTC GOMAXPROCS=6
EOT
chmod 600 env
source ./env
for ((i=0;i<90;i++)); do
 if docker exec -e MYSQL_PWD="$pw" "$mysql_id" mysql -h127.0.0.1 -uroot -e 'SELECT version()' 2>/dev/null; then break; fi
 sleep 1
done
[[ $i -lt 90 && -r "$MC/cpu.stat" && -r "$RC/memory.current" ]] || { echo "Check MySQL startup and Docker cgroup driver" >&2; exit 1; }
# Keep the correctness gate before all timed stages.
(cd B; GCFEED_TEST_REDIS_ADDR="$RD" GCFEED_TEST_MYSQL_DSN="$MY" go test -race -count=1 -json ./... >../correctness.json)
./seed "$small" "$noise1" "$authors" > "raw/seed$small.log"
bash "$here/stage.sh" "$small" 3
./seed "$large" "$noise2" "$authors" > "raw/seed$large.log"
bash "$here/stage.sh" "$large" 4
docker stop "$redis_id"
export DATA_DB=4
for v in A B C; do
 bin=B
 if [[ $v == A ]]; then bin=A; fi
 ./probe$bin "$v" "$large" down 8 512 1 mixed > "raw/$large/m-down-$v.jsonl" 2>"down-$v.log"
done
python3 "$here/report.py"
python3 "$here/charts.py"
echo "Results directory $work"
