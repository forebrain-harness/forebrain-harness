package hftok

/*
#cgo darwin,arm64 LDFLAGS: -L${SRCDIR}/../../../third_party/libtokenizers/darwin_arm64
#cgo darwin,amd64 LDFLAGS: -L${SRCDIR}/../../../third_party/libtokenizers/darwin_amd64
#cgo linux,amd64 LDFLAGS: -L${SRCDIR}/../../../third_party/libtokenizers/linux_amd64
#cgo linux,arm64 LDFLAGS: -L${SRCDIR}/../../../third_party/libtokenizers/linux_arm64
// windows: the Rust-built libtokenizers.a references NT symbols (NtCreateFile,
// RtlNtStatusToDosError, ...) that only ntdll exports. GNU ld resolves archives
// left to right and these flags precede the daulet module's own -ltokenizers,
// so the tokenizers family and -lntdll must share one archive group.
//
// -lwinfutex is the import stub for the Windows 8 futex APIs (WaitOnAddress,
// WakeByAddressSingle, WakeByAddressAll) that Rust's standard library uses
// for its once-cells and thread parking. They live in the
// api-ms-win-core-synch-l1-2-0 API set, and a mingw-w64 whose kernel32
// import library does not list them cannot resolve them: the link dies with
// "undefined reference to `WaitOnAddress'". The stub is written by
// scripts/fetch-libtokenizers.sh next to the archive it belongs to.
#cgo windows,amd64 LDFLAGS: -L${SRCDIR}/../../../third_party/libtokenizers/windows_amd64 -Wl,--start-group -ltokenizers -lntdll -lwinfutex -lm -lstdc++ -lws2_32 -luserenv -Wl,--end-group
*/
import "C"
