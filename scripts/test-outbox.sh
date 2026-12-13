#!/usr/bin/env bash
# Only disposable instances. The outage test stops the broker application inside this container.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../apps/api"
mysql_id=
redis_id=
mq_id=
cleanup_outbox() {
  for id in "$mq_id" "$redis_id" "$mysql_id"; do
    if [[ -n "$id" ]]; then docker container rm --force --volumes "$id" >/dev/null; fi
  done
}
trap cleanup_outbox EXIT
pw=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
mysql_id=$(docker run -d -p 127.0.0.1::3306 -e MYSQL_ROOT_PASSWORD="$pw" mysql:8.4)
redis_id=$(docker run -d -p 127.0.0.1::6379 redis:7.4-alpine)
mq_id=$(docker run -d -p 127.0.0.1::5672 --label gcfeed.disposable-outbox="$pw" \
  -e RABBITMQ_DEFAULT_USER=outbox -e RABBITMQ_DEFAULT_PASS="$pw" rabbitmq:3.13-management-alpine)
for ((i=0;i<90;i++)); do
  if docker exec -e MYSQL_PWD="$pw" "$mysql_id" mysql -h127.0.0.1 -uroot -e 'SELECT 1' >/dev/null 2>&1 &&
     docker exec "$redis_id" redis-cli ping | grep -q PONG &&
     docker exec "$mq_id" rabbitmq-diagnostics -q check_port_connectivity >/dev/null 2>&1; then break; fi
  sleep 1
done
if ((i>=90)); then echo "Outbox fixtures failed to start" >&2; exit 1; fi
export GCFEED_TEST_MYSQL_DSN="root:$pw@tcp($(docker port "$mysql_id" 3306/tcp))/?parseTime=true&loc=Local"
export GCFEED_TEST_REDIS_ADDR="$(docker port "$redis_id" 6379/tcp)"
export GCFEED_TEST_AMQP_URL="amqp://outbox:$pw@$(docker port "$mq_id" 5672/tcp)/"
export GCFEED_TEST_MQ_CONTAINER="$mq_id"
# Keep the TCP write-timeout test separate from the broker shutdown.
if (( $# )); then
  go test -count=1 -p 1 "$@" ./...
else
  go test -count=1 -p 1 ./...
  go test -race -count=1 -p 1 ./...
  go vet ./...
fi
