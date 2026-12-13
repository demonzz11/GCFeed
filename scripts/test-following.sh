#!/usr/bin/env bash
# Run Go tests with disposable, loopback-only stores matching apps/docker-compose.yml.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../apps/api"

mysql_id=
redis_id=
cleanup_following_tests() {
  if [[ -n "$mysql_id" ]]; then docker rm --force --volumes "$mysql_id" >/dev/null; fi
  if [[ -n "$redis_id" ]]; then docker rm --force --volumes "$redis_id" >/dev/null; fi
}
trap cleanup_following_tests EXIT

password=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
redis_id=$(docker run --detach --publish 127.0.0.1::6379 redis:7.4-alpine)
mysql_id=$(docker run --detach --publish 127.0.0.1::3306 --env MYSQL_ROOT_PASSWORD="$password" mysql:8.4)
for ((attempt=0; attempt<90; attempt++)); do
  if docker exec --env MYSQL_PWD="$password" "$mysql_id" mysql --host=127.0.0.1 --user=root --execute='SELECT 1' >/dev/null 2>&1 &&
     docker exec "$redis_id" redis-cli ping | grep -q PONG; then
    GCFEED_TEST_MYSQL_DSN="root:$password@tcp($(docker port "$mysql_id" 3306/tcp))/?parseTime=true&loc=Local"
    GCFEED_TEST_REDIS_ADDR=$(docker port "$redis_id" 6379/tcp)
    export GCFEED_TEST_MYSQL_DSN GCFEED_TEST_REDIS_ADDR
    go test -count=1 "$@" ./...
    exit 0
  fi
  sleep 1
done
echo "Temporary MySQL or Redis did not start within 90 seconds" >&2
exit 1
