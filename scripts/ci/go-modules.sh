#!/bin/sh
# Download before compiling so only transient fetches need retrying.
set -eu
for delay in 2 5; do
    if go mod download; then
        exec go mod verify
    fi
    sleep "$delay"
done
go mod download
go mod verify
