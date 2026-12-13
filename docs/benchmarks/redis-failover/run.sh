#!/usr/bin/env bash
# Run only against the two disposable loopback containers created below.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(git -C "$here" rev-parse --show-toplevel)
runner="$here/../following/runner"
work=$(mktemp -d "${TMPDIR:-/tmp}/gcfeed-failover.XXXXXXXX")
echo "Work directory $work"
cd "$work"
cp -a "$root/apps/api" updated-src
cp -r "$runner/probe" updated-src/
cp "$here/fault.go" updated-src/probe/
(cd updated-src; patch --batch -p0 <"$here/probe.patch"; go mod download github.com/redis/go-redis/v9)
cp -r "$(go env GOMODCACHE)/github.com/redis/go-redis/v9@v9.19.0" redis
chmod -R u+w redis
python3 "$here/instrument.py"
cp -a updated-src base-src
(
 cd base-src
 gzip -dc "$here/baseline.patch.gz" | patch --batch -p0
 mv internal/application/feed/failover.go ../disabled.go
 sha256sum -c <(sed -e 's|apps/api/||' "$here/../following/source.sha256")
 cp -r "$runner/fixture" .
 go build -o ../seed ./fixture
)
cp -a base-src only-src
cp -a updated-src local-src
# Ablations in throwaway modules only.
sed -i -e 's/200 \* time.Millisecond/20 * time.Millisecond/g;s/100 \* time.Millisecond/20 * time.Millisecond/g;/PoolTimeout:/a\        MaxRetries: -1, DialerRetries:1, ContextTimeoutEnabled:true,' only-src/internal/infra/cache/redis.go
sed -i 's/g.failures >= 2/g.failures >= 999999/' local-src/internal/application/feed/failover.go
for v in base only local updated; do
 (
  cd "$v-src"
  if [[ "$v" == updated || "$v" == local ]]; then
   sed -i 's/client = cache.NewRedisClient/client = cache.NewFeedRedisClient/' probe/main.go
  fi
  go mod edit -replace=github.com/redis/go-redis/v9=../redis
  go build -o "../$v" ./probe
 )
done
if [[ ${BUILD_ONLY:-0} == 1 ]]; then exit 0; fi

mysql_id=
redis_id=
cleanup_benchmark() {
 for id in "$mysql_id" "$redis_id"; do
  if [[ -n "$id" ]]; then
   docker stop "$id" >/dev/null || true
   docker container rm --volumes "$id" >/dev/null || true
  fi
 done
 if [[ -f ./env ]]; then unlink ./env; fi
}
trap cleanup_benchmark EXIT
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
export DATA_DB=3
./seed 40000 20000 1600 >seed.log
./base base 40000 index
./base base 40000 manifest >manifest
python3 - "$here/../following/requests.jsonl" <<'PY'
import json,sys
requests=[r for r in map(json.loads,open(sys.argv[1])) if r.pop("Size")==40000]
actual=list(map(json.loads,open("manifest")))
for r in actual:
    r["Expected"]=bytes(r["Expected"]).hex()
assert len(requests)==32 and requests==actual
PY

for v in base updated; do
 "./$v" "$v" 40000 normal 8 512 1 >>measurements.jsonl
 sleep 16
 for args in 'refused 8 512' 'slow 8 128' 'stall 8 128' 'pressure 96 384' 'timeline 1 1' 'dialstall 8 32'; do
  "./$v" "$v" 40000 $args 1 >>measurements.jsonl 2>>"$v.log"
 done
 for i in 2 3 4 5; do
  "./$v" "$v" 40000 normal 8 512 "$i" >>measurements.jsonl
 done
done
for v in only local; do
 for args in 'slow 8 128' 'stall 8 128' 'pressure 96 384'; do
  "./$v" "$v" 40000 $args 1 >>measurements.jsonl 2>>"$v.log"
 done
done
gzip -n measurements.jsonl
python3 "$here/report.py" >summary.csv
