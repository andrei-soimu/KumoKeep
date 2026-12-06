#!/bin/sh
# Prints the flutter build flags for a release tag (default: the tag on
# HEAD), or nothing when there isn't one, so pubspec.yaml's version is used.
# With --pubspec, prints the version as pubspec.yaml must have it for that
# tag (F-Droid builds from pubspec.yaml; release.yml checks they agree).
#
#   v1.2.3       → --build-name=1.2.3 --build-number=100200399
#   v1.2.3-rc.2  → --build-name=1.2.3-rc.2 --build-number=100200302
#   --pubspec v1.2.3 → 1.2.3+100200399
#
# The build number (Android's versionCode) must grow with every release a
# phone may update to: major, minor and patch take three digits each, then
# two for the pre-release number (99 for the release itself, so 1.2.3-rc.2
# comes before 1.2.3). Android caps it at 2100000000: major 20 at most.
set -eu

pubspec=
if [ "${1:-}" = --pubspec ]; then
  pubspec=1
  shift
fi
tag=${1:-$(git describe --tags --exact-match --match 'v[0-9]*' 2>/dev/null || true)}
[ -n "$tag" ] || exit 0

name=${tag#v}
core=${name%%-*}
pre=
[ "$core" = "$name" ] || pre=${name#*-}

echo "$core" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || { echo "not a version tag: $tag" >&2; exit 1; }
IFS=. read -r major minor patch <<EOF
$core
EOF
[ "$minor" -lt 1000 ] && [ "$patch" -lt 1000 ] && [ "$major" -le 20 ] || { echo "version out of range: $tag" >&2; exit 1; }

if [ -z "$pre" ]; then
  n=99
else
  # rc.2, beta.3, alpha1: the trailing number.
  n=$(echo "$pre" | grep -Eo '[0-9]+$' || true)
  [ -n "$n" ] && [ "$n" -ge 1 ] && [ "$n" -le 98 ] || { echo "pre-release needs a number from 1 to 98: $tag" >&2; exit 1; }
fi

# Without leading zeros, so the shell doesn't read them as octal.
code=$(( (major * 1000000 + minor * 1000 + patch) * 100 + $(echo "$n" | sed 's/^0*//;s/^$/0/') ))
if [ -n "$pubspec" ]; then
  echo "$name+$code"
else
  echo "--build-name=$name --build-number=$code"
fi
