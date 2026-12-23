#!/bin/sh
# Builds dist/Rah.app for this Mac.
set -e
cd "$(dirname "$0")/.."
export MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-O2 -mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
V=$(sed -n 's/^const Version = "\(.*\)"/\1/p' engine/helper.go)
A=dist/Rah.app/Contents
rm -rf dist/Rah.app && mkdir -p $A/MacOS $A/Resources
go build -tags production -trimpath -ldflags="-s -w" -o $A/MacOS/Rah .
cp icons/app.icns $A/Resources/app.icns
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
