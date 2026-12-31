#!/bin/sh
# Builds dist/Rah.app for this Mac. "build/mac.sh release" builds it for every Mac and packs dist/Rah.dmg.
set -e
cd "$(dirname "$0")/.."
export MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-O2 -mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
V=$(sed -n 's/^var Version = "\([^"]*\)".*/\1/p' engine/helper.go)
A=dist/Rah.app/Contents
rm -rf dist/Rah.app && mkdir -p $A/MacOS $A/Resources
build() { go build -tags production -trimpath -ldflags="-s -w" -o "$1" .; }
if [ "$1" = release ]; then
  T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
  CGO_ENABLED=1 GOARCH=arm64 CC="clang -arch arm64" build "$T/arm64"
  CGO_ENABLED=1 GOARCH=amd64 CC="clang -arch x86_64" build "$T/amd64"
  lipo -create -output $A/MacOS/Rah "$T/arm64" "$T/amd64"
else
  build $A/MacOS/Rah
fi
cp icons/app.icns THIRD-PARTY-LICENSES.txt $A/Resources/
cat > $A/Info.plist <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>Rah</string>
<key>CFBundleDisplayName</key><string>Rah</string>
<key>CFBundleIdentifier</key><string>app.rah</string>
<key>CFBundleExecutable</key><string>Rah</string>
<key>CFBundleIconFile</key><string>app</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>$V</string>
<key>CFBundleVersion</key><string>$V</string>
<key>LSMinimumSystemVersion</key><string>13.0</string>
<key>NSHighResolutionCapable</key><true/>
</dict></plist>
P
codesign --force --sign - --identifier app.rah dist/Rah.app
echo "dist/Rah.app $V, $(du -sh dist/Rah.app | cut -f1)"
if [ "$1" = release ]; then
  mkdir "$T/dmg" && cp -R dist/Rah.app "$T/dmg/" && ln -s /Applications "$T/dmg/Applications"
  hdiutil create -quiet -ov -volname Rah -fs HFS+ -format ULMO -srcfolder "$T/dmg" dist/Rah.dmg
  echo "dist/Rah.dmg $(du -h dist/Rah.dmg | cut -f1)"
fi
