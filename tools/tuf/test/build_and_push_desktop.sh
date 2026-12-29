#!/bin/bash

set -ex

source ./tools/tuf/test/load_orbit_version_vars.sh

# Same as create_repository.sh: without this, clang sets the Mach-O minimum OS to the build host's
# SDK version, and Fleet Desktop built on a newer macOS fails to launch on older ones (LSOpen error -10825).
if [[ "$(uname -s)" == "Darwin" ]]; then
    export MACOSX_DEPLOYMENT_TARGET=${MACOSX_DEPLOYMENT_TARGET:-15}
    export CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
fi

export FLEET_DESKTOP_VERSION=$ORBIT_VERSION

make desktop-windows
./tools/tuf/test/push_target.sh windows desktop fleet-desktop.exe $FLEET_DESKTOP_VERSION
rm fleet-desktop.exe

make desktop-windows-arm64
./tools/tuf/test/push_target.sh windows-arm64 desktop fleet-desktop.exe $FLEET_DESKTOP_VERSION
rm fleet-desktop.exe

make desktop-linux
./tools/tuf/test/push_target.sh linux desktop desktop.tar.gz $FLEET_DESKTOP_VERSION
rm desktop.tar.gz

make desktop-linux-arm64
./tools/tuf/test/push_target.sh linux-arm64 desktop desktop.tar.gz $FLEET_DESKTOP_VERSION
rm desktop.tar.gz

FLEET_DESKTOP_VERBOSE=1 make desktop-app-tar-gz
./tools/tuf/test/push_target.sh macos desktop desktop.app.tar.gz $FLEET_DESKTOP_VERSION
rm desktop.app.tar.gz

echo "Done. Fleet Desktop $FLEET_DESKTOP_VERSION built and pushed..."
