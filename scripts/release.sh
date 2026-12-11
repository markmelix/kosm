#!/usr/bin/env bash
set -euo pipefail

version_pattern='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'

main() {
  if [[ $# != 2 ]]; then
    echo 'Usage: release.sh {tag|prepare|draft|changes} <increment or tag>' >&2
    return 1
  fi

  local command=$1
  local value=$2

  if [[ $command == tag ]]; then
    create_tag "$value"
    return
  fi

  if [[ ! $value =~ $version_pattern ]]; then
    echo "Expected a release tag in vX.Y.Z format, got $value." >&2
    return 1
  fi

  case $command in
    prepare) prepare_assets "$value" ;;
    draft) publish_draft "$value" ;;
    changes) release_changes "$value" ;;
    *) echo "Unknown release command: $command" >&2; return 1 ;;
  esac
}

create_tag() {
  local bump=$1
  local commit previous version confirmation

  commit=$(checked_main_commit)
  previous=$(previous_tag "$commit")
  version=$(next_version "$bump" "$previous")

  if git show-ref --verify --quiet "refs/tags/$version"; then
    echo "Tag $version already exists." >&2
    return 1
  fi

  printf 'Proposed release: %s\n\n' "$version"
  write_notes "$commit" "$previous"
  printf '\nCreate and push %s? [y/N] ' "$version"

  if ! read -r confirmation || [[ $confirmation != [yY] && $confirmation != [yY][eE][sS] ]]; then
    echo 'Release cancelled.'
    return
  fi

  if [[ $(checked_main_commit) != "$commit" ]]; then
    echo 'The checkout or origin/main changed. Review the release again.' >&2
    return 1
  fi

  git tag -a "$version" "$commit" -m "$version"
  git push origin "refs/tags/$version"
}

checked_main_commit() {
  if [[ $(git branch --show-current) != main || -n $(git status --porcelain) ]]; then
    echo 'Start from a clean main branch.' >&2
    return 1
  fi

  git fetch origin main --tags >&2 || return 1

  local commit
  commit=$(git rev-parse HEAD)
  if [[ $commit != "$(git rev-parse origin/main)" ]]; then
    echo 'Update main to match origin/main before releasing.' >&2
    return 1
  fi

  printf '%s\n' "$commit"
}

next_version() {
  local bump=$1
  local previous=$2

  if [[ -z $previous && $bump != minor ]]; then
    echo 'Start with just release-minor to create v0.1.0.' >&2
    return 1
  fi

  [[ ${previous:-v0.0.0} =~ $version_pattern ]]
  local major=${BASH_REMATCH[1]}
  local minor=${BASH_REMATCH[2]}
  local patch=${BASH_REMATCH[3]}

  case $bump in
    patch)
      patch=$((patch + 1))
      ;;
    minor)
      minor=$((minor + 1))
      patch=0
      ;;
    major)
      major=$((major + 1))
      minor=0
      patch=0
      ;;
    *)
      echo "Unknown release increment: $bump" >&2
      return 1
      ;;
  esac

  printf 'v%s.%s.%s\n' "$major" "$minor" "$patch"
}

previous_tag() {
  local commit=$1
  local before=${2:-}
  local candidate tags

  tags=$(git tag --merged "$commit" --sort=-version:refname) || return 1
  while IFS= read -r candidate; do
    if [[ -n $before ]]; then
      if [[ $candidate == "$before" ]]; then
        before=""
      fi
      continue
    fi

    if [[ $candidate =~ $version_pattern ]]; then
      printf '%s\n' "$candidate"
      return
    fi
  done <<< "$tags"
}

release_changes() {
  local version=$1
  local commit previous

  commit=$(git rev-parse "refs/tags/$version^{commit}")
  previous=$(previous_tag "$commit" "$version")
  git log --reverse --format='%H%x09%s' "${previous:+$previous..}$commit"
}

write_notes() {
  local commit=$1
  local previous=$2

  printf '### Changes\n\n'
  git log --reverse --format='- %s (%h)' "${previous:+$previous..}$commit"
}

prepare_assets() {
  local version=$1
  local commit platform

  commit=$(git rev-parse "refs/tags/$version^{commit}")
  if [[ $(git rev-parse HEAD) != "$commit" ]] ||
      ! git merge-base --is-ancestor "$commit" origin/main; then
    echo 'The release must build the tagged commit from main.' >&2
    return 1
  fi

  mkdir -p dist
  cp LICENSE dist/LICENSE

  for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
    archive_cli "$version" "${platform%/*}" "${platform#*/}"
  done

  git archive --prefix="kosm-$version/" --format=tar.gz "$commit" \
    > "dist/kosm-$version-source.tar.gz"
  (cd dist && sha256sum "kosm-$version-"*.tar.gz "kosm-$version-"*.zip > SHA256SUMS)
}

archive_cli() {
  local version=$1
  local os=$2
  local arch=$3
  local archive="kosm-$version-$os-$arch"
  local executable=kosm

  if [[ $os == windows ]]; then
    executable=kosm.exe
  fi

  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -o "dist/$executable" ./cmd/kosm-cli

  if [[ $os == windows ]]; then
    (cd dist && zip -q "$archive.zip" "$executable" LICENSE)
  else
    tar -C dist -czf "dist/$archive.tar.gz" "$executable" LICENSE
  fi

  rm -- "dist/$executable"
}

publish_draft() {
  local version=$1
  local release url

  if release=$(gh release view "$version" --json isDraft,url 2>/dev/null); then
    if [[ $(jq -r .isDraft <<< "$release") != true ]]; then
      echo "Release $version is already published." >&2
      return 1
    fi
    url=$(jq -er .url <<< "$release")
  else
    python3 scripts/release-notes.py "$version" --generate > dist/notes.md
    url=$(gh release create "$version" --draft --verify-tag \
      --title "$version" --notes-file dist/notes.md)
  fi

  gh release upload "$version" \
    "dist/kosm-$version-"*.tar.gz "dist/kosm-$version-"*.zip dist/SHA256SUMS --clobber
  printf 'Review and publish the [draft release](%s).\n' "$url" >> "$GITHUB_STEP_SUMMARY"
}

main "$@"
