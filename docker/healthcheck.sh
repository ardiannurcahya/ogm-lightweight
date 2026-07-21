#!/bin/sh
set -eu

port="${MEMORY_SERVER_ADDRESS##*:}"
exec wget -q -O /dev/null "http://127.0.0.1:${port}/health"
