#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "$0")/../.." && pwd)"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT

cat > "$test_dir/pg_dump" <<'STUB'
#!/bin/sh
printf 'postgres-dump'
STUB

cat > "$test_dir/aws" <<'STUB'
#!/bin/sh
printf '%s\n' "$*" > "$AWS_ARGS_FILE"
cat > "$DUMP_CAPTURE"
STUB

chmod +x "$test_dir/pg_dump" "$test_dir/aws"
export AWS_ARGS_FILE="$test_dir/aws-args"
export DUMP_CAPTURE="$test_dir/dump"
export DATABASE_URL="postgres://project:test@postgres/project_one"
export S3_BUCKET="project-one-test-backups"
export S3_PREFIX="nightly"
export S3_ENDPOINT_URL="https://objects.example.test"
export PATH="$test_dir:$PATH"

bash "$repo_root/deploy/backup/backup.sh"

grep -q -- '--endpoint-url https://objects.example.test s3 cp - s3://project-one-test-backups/nightly/' "$AWS_ARGS_FILE"
grep -q -- '--sse AES256' "$AWS_ARGS_FILE"
grep -q '^postgres-dump$' "$DUMP_CAPTURE"

printf 'Backup upload command and streamed dump verified.\n'
