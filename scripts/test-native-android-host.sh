#!/usr/bin/env bash
set -euo pipefail
project_dir="$(cd "$(dirname "$0")/.." && pwd)"
cd "$project_dir"
output="$project_dir/.cache/nsh/android-host-tests"
mkdir -p "$output"
javac -source 17 -target 17 -d "$output" \
  native/android/src/io/github/gopurr/nativeapp/Haptics.java \
  native/android/src/io/github/gopurr/nativeapp/NativeCallLane.java \
  native/android/src/io/github/gopurr/nativeapp/NetworkTracker.java \
  native/android/src/io/github/gopurr/nativeapp/SessionMachine.java \
  native/android/src/io/github/gopurr/nativeapp/TunnelOwnership.java \
  native/android/src/io/github/gopurr/nativeapp/TrafficText.java \
  native/android/src/io/github/gopurr/nativeapp/UpdateProxy.java \
  native/android/src/io/github/gopurr/nativeapp/VpnTileState.java \
  native/android/test/host/HapticsTest.java \
  native/android/test/host/NativeCallLaneTest.java \
  native/android/test/host/NetworkTrackerTest.java \
  native/android/test/host/SessionMachineTest.java \
  native/android/test/host/TrafficTextTest.java \
  native/android/test/host/UpdateProxyTest.java \
  native/android/test/host/VpnTileStateTest.java
java -ea -cp "$output" io.github.gopurr.nativeapp.HapticsTest
java -ea -cp "$output" io.github.gopurr.nativeapp.NativeCallLaneTest
java -ea -cp "$output" io.github.gopurr.nativeapp.NetworkTrackerTest
java -ea -cp "$output" io.github.gopurr.nativeapp.SessionMachineTest
java -ea -cp "$output" io.github.gopurr.nativeapp.TrafficTextTest
java -ea -cp "$output" io.github.gopurr.nativeapp.VpnTileStateTest
# preferIPv6Addresses makes getLoopbackAddress() return ::1, as Android does.
# The update client must still dial 127.0.0.1, where mihomo is bound.
java -ea -Djava.net.preferIPv6Addresses=true -cp "$output" io.github.gopurr.nativeapp.UpdateProxyTest
