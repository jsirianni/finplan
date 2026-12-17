#!/usr/bin/env bash
# Disposable loopback database for TestPostgresVerifiedTLS only.
set -euo pipefail
umask 077
fixture=$(mktemp -d)
container=
cleanup() {
  if [[ -n "$container" ]]; then docker rm -fv "$container" >/dev/null; fi
  rm -rf -- "$fixture"
}
trap cleanup EXIT

# Only the server leaf and key enter the container.
mkdir "$fixture/server"
for ca in trusted unrelated; do
  openssl req -new -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=$ca" \
    -addext 'basicConstraints=critical,CA:TRUE' \
    -keyout "$fixture/$ca.key" -out "$fixture/$ca.pem" 2>/dev/null
done
openssl req -new -newkey rsa:2048 -nodes -subj '/CN=localhost' \
  -keyout "$fixture/server/server.key" -out "$fixture/server.csr" 2>/dev/null
printf 'subjectAltName=DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' > "$fixture/extensions"
openssl x509 -req -in "$fixture/server.csr" -CA "$fixture/trusted.pem" \
  -CAkey "$fixture/trusted.key" -CAcreateserial -days 1 -extfile "$fixture/extensions" \
  -out "$fixture/server/server.crt"

image=postgres:17.12-bookworm@sha256:1eff563f6c868b9b433566e9f3cf6e5c79fbd3b95bf70ec7277d376cdbfc50d7
POSTGRES_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD
container=$(docker run -d -p 127.0.0.1::5432 -e POSTGRES_PASSWORD -e POSTGRES_DB=tls_test \
  -v "$fixture/server:/leaf:ro" --entrypoint bash "$image" -ec '
    install -o postgres -m 0600 /leaf/server.key /tmp/server.key
    install -o postgres -m 0644 /leaf/server.crt /tmp/server.crt
    exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/server.crt -c ssl_key_file=/tmp/server.key
  ')
unset POSTGRES_PASSWORD
# TCP starts only after the image completes socket-only initialization.
timeout 60 bash -c 'until docker exec "$1" pg_isready -q -h 127.0.0.1 -U postgres -d tls_test; do sleep 1; done' _ "$container"

password=$(openssl rand -hex 24)
docker exec -i "$container" psql -X -v ON_ERROR_STOP=1 -U postgres -d tls_test <<SQL
CREATE ROLE planner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD '$password';
GRANT CONNECT ON DATABASE tls_test TO planner;
CREATE SCHEMA plans AUTHORIZATION planner;
CREATE SCHEMA restricted;
GRANT USAGE ON SCHEMA restricted TO planner;
SQL

endpoint=$(docker port "$container" 5432/tcp)
export FINPLAN_TEST_POSTGRES_URL="postgres://planner:$password@$endpoint/tls_test?sslmode=verify-full&sslrootcert=$fixture/trusted.pem&search_path=plans"
go test -count=1 -tags postgres_tls -run '^TestPostgresVerifiedTLS$' -v ./cmd/finplan
