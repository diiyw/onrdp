#!/bin/sh
# Regenerate the embedded DEX with Android SDK Platform 35 and Build Tools 35.0.0.
set -eu
cd "$(dirname "$0")"
sdk=${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK directory}
platform="$sdk/platforms/android-35/android.jar"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
javac --release 8 -g:none -cp "$platform" -d "$work" AppInfo.java InputFocus.java
"$sdk/build-tools/35.0.0/d8" --min-api 21 --lib "$platform" --output "$work" "$work/onrdp/AppInfo.class"
cp "$work/classes.dex" appinfo.dex
"$sdk/build-tools/35.0.0/d8" --min-api 21 --lib "$platform" --output "$work" "$work/onrdp/InputFocus.class"
cp "$work/classes.dex" focus.dex
