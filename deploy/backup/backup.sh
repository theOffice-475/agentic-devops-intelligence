#!/bin/ash
set -eu

: "${DATABASE_URL:?DATABASE_URL is required}"
: "${S3_BUCKET:?S3_BUCKET is required}"

prefix="${S3_PREFIX:-project-one/postgres}"
timestamp="$(date -u +%Y%m%dT%H%M%SZ)"
destination="s3://${S3_BUCKET%/}/${prefix#/}/${timestamp}.dump"

set -o pipefail
pg_dump --format=custom --no-owner "$DATABASE_URL" |
  if [ -n "${S3_ENDPOINT_URL:-}" ]; then
    aws --endpoint-url "$S3_ENDPOINT_URL" s3 cp - "$destination" --sse AES256
  else
    aws s3 cp - "$destination" --sse AES256
  fi

printf 'Backup uploaded to %s\n' "$destination"
