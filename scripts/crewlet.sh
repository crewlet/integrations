#!/bin/sh
# The engine's `crewlet` command, run here in a container.
#
# FROM THE ENGINE'S MAIN BRANCH, never a pin: the module format still moves with it, and no
# release has this command yet.
exec docker run --rm --pull=always -u "$(id -u):$(id -g)" -v "$PWD:$PWD" -w "$PWD" \
  -e CREWLET_REGISTRY_USER -e CREWLET_REGISTRY_TOKEN -e CREWLET_STORE_SIGNING_KEY \
  ghcr.io/crewlet/crewlet:main "$@"
