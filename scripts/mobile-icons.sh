#!/bin/sh
# Renders the mobile app's PNG icons: legacy Android launcher icons and the
# store icon from the desktop icon, and the iOS app icons (full bleed, no
# transparency) from mobile/packaging/icon/ios.svg. Android 8+ uses the
# vector adaptive icon (res/drawable/ic_launcher_foreground.xml and
# res/mipmap-anydpi-v26). Needs rsvg-convert and ImageMagick.
set -eu
cd "$(dirname "$0")/.."

mark=desktop/packaging/io.kumokeep.Desktop.svg
res=mobile/android/app/src/main/res
for pair in mdpi:48 hdpi:72 xhdpi:96 xxhdpi:144 xxxhdpi:192; do
  density=$(echo "$pair" | cut -d: -f1)
  size=$(echo "$pair" | cut -d: -f2)
  rsvg-convert -w "$size" -h "$size" "$mark" -o "$res/mipmap-$density/ic_launcher.png"
done

mkdir -p mobile/fastlane/metadata/android/en-US/images
rsvg-convert -w 512 -h 512 "$mark" -o mobile/fastlane/metadata/android/en-US/images/icon.png

ios=mobile/ios/Runner/Assets.xcassets/AppIcon.appiconset
for f in "$ios"/Icon-App-*.png; do
  # Icon-App-83.5x83.5@2x.png → 167
  size=$(basename "$f" | sed -E 's/Icon-App-([0-9.]+)x[0-9.]+@([0-9])x\.png/\1 \2/' | awk '{ printf "%d", $1 * $2 }')
  rsvg-convert -w "$size" -h "$size" mobile/packaging/icon/ios.svg |
    magick - -background '#7ca7ff' -alpha remove -alpha off "$f"
done
