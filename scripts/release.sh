#!/usr/bin/env bash
set -euo pipefail

version_pattern='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

latest_tag() {
  local candidate before=""
  if [[ -n ${2:-} ]] && git show-ref --verify --quiet "refs/tags/$2"; then
    before=$2
  fi
  while IFS= read -r candidate; do
    if [[ -n $before ]]; then
      if [[ $candidate == "$before" ]]; then
        before=""
      fi
    elif [[ $candidate =~ $version_pattern ]]; then
      printf '%s\n' "$candidate"
      return
    fi
  done < <(git tag --merged "$1" --sort=-version:refname)
}

write_notes() {
  local previous range
  previous=$(latest_tag "$1" "$2")
  range=$1
  if [[ -n $previous ]]; then
    range="$previous..$1"
  fi
  printf '### Changes\n\n'
  git log --format='- %s (%h)' "$range"
}

tag_release() {
  local bump=$1 previous version target major minor patch answer
  if [[ $(git branch --show-current) != main || -n $(git status --porcelain) ]]; then
    echo 'Start from a clean main branch.' >&2
    return 1
  fi
  git fetch origin main --tags
  target=$(git rev-parse HEAD)
  if [[ $target != "$(git rev-parse origin/main)" ]]; then
    echo 'Update main to match origin/main before releasing.' >&2
    return 1
  fi

  previous=$(latest_tag "$target")
  if [[ -z $previous && $bump != minor ]]; then
    echo 'Start with just release-minor to create v0.1.0.' >&2
    return 1
  fi
  [[ ${previous:-v0.0.0} =~ $version_pattern ]]
  major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}
  case $bump in
    patch) patch=$((patch + 1)) ;;
    minor) minor=$((minor + 1)); patch=0 ;;
    major) major=$((major + 1)); minor=0; patch=0 ;;
    *) echo "Unknown release increment: $bump" >&2; return 1 ;;
  esac
  version="v$major.$minor.$patch"
  if git show-ref --verify --quiet "refs/tags/$version"; then
    echo "Tag $version already exists." >&2
    return 1
  fi

  printf 'Proposed release: %s\n\n' "$version"
  write_notes "$target" "$version"
  printf '\nCreate and push %s? [y/N] ' "$version"
  if ! read -r answer || [[ $answer != [yY] && $answer != [yY][eE][sS] ]]; then
    echo 'Release cancelled.'
    return
  fi

  git fetch origin main
  if [[ $(git branch --show-current) != main || -n $(git status --porcelain) ||
        $(git rev-parse HEAD) != "$target" || $(git rev-parse origin/main) != "$target" ]]; then
    echo 'The checkout or origin/main changed. Review the release again.' >&2
    return 1
  fi
  git tag -a "$version" "$target" -m "$version"
  git push origin "refs/tags/$version"
}

prepare_assets() {
  local version=$1 target platform os arch name executable
  [[ $version =~ $version_pattern ]]
  target=$(git rev-parse "refs/tags/$version^{commit}")
  if [[ $(git rev-parse HEAD) != "$target" ]] ||
      ! git merge-base --is-ancestor "$target" origin/main; then
    echo 'The release must build the tagged commit from main.' >&2
    return 1
  fi
  mkdir -p dist
  write_notes "$target" "$version" > dist/notes.md
  for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
    os=${platform%/*}
    arch=${platform#*/}
    name="kosm-$version-$os-$arch"
    executable=kosm
    if [[ $os == windows ]]; then
      executable=kosm.exe
    fi
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -o "dist/$executable" ./cmd/kosm
    if [[ $os == windows ]]; then
      (cd dist && zip -q "$name.zip" "$executable")
    else
      tar -C dist -czf "dist/$name.tar.gz" "$executable"
    fi
    rm -- "dist/$executable"
  done
  git archive --prefix="kosm-$version/" --format=tar.gz "$target" > "dist/kosm-$version-source.tar.gz"
  (cd dist && sha256sum ./*.tar.gz ./*.zip > SHA256SUMS)
}

draft_release() {
  local version=$1 release url
  [[ $version =~ $version_pattern ]]
  if release=$(gh release view "$version" --json isDraft,url 2>/dev/null); then
    if [[ $(jq -r .isDraft <<< "$release") != true ]]; then
      echo "Release $version is already published." >&2
      return 1
    fi
    url=$(jq -er .url <<< "$release")
  else
    url=$(gh release create "$version" --draft --verify-tag       --title "$version" --notes-file dist/notes.md)
  fi
  gh release upload "$version" dist/*.tar.gz dist/*.zip dist/SHA256SUMS --clobber
  printf 'Review and publish the [draft release](%s).\n' "$url" >> "$GITHUB_STEP_SUMMARY"
}

case ${1:-} in
  tag) tag_release "$2" ;;
  prepare) prepare_assets "$2" ;;
  draft) draft_release "$2" ;;
  notes) write_notes "$(git rev-parse "refs/tags/$2^{commit}")" "$2" ;;
  *) echo 'Usage: release.sh {tag|prepare|draft|notes} <increment or tag>' >&2; exit 1 ;;
esac
