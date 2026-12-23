#!/usr/bin/env bash
set -euo pipefail

work_dir=$(mktemp -d)
trap 'rm -rf -- "$work_dir"' EXIT
chmod 700 "$work_dir"
umask 077
: "${HOMELAB_DEPLOY_KEY:?missing Homelab deploy key}"
printf '%s\n' "$HOMELAB_DEPLOY_KEY" | tr -d '\r' >"$work_dir/key"
unset HOMELAB_DEPLOY_KEY
printf '%s\n' 'github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl' >"$work_dir/known_hosts"
export GIT_SSH_COMMAND="ssh -F /dev/null -p 443 -o Hostname=ssh.github.com -o HostKeyAlias=github.com -o StrictHostKeyChecking=yes -o UserKnownHostsFile='$work_dir/known_hosts' -o GlobalKnownHostsFile=/dev/null -o HostKeyAlgorithms=ssh-ed25519 -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o ConnectTimeout=15 -i '$work_dir/key'"

git clone --depth 1 --branch main git@github.com:alchemmist/homelab.git "$work_dir/homelab"
schema="$work_dir/homelab/deploy/kosm/upstream/install/crd.yaml"
if ! grep -Fq 'name: kosmbuilds.platform.kosm.io' "$schema"; then
  printf '%s\n' '::notice::Kosm images were published. Promote them after Homelab installs the Git build schema and RBAC.'
  exit 0
fi

manifest=deploy/kosm/kustomization.yaml
mcp_manifest=deploy/kosm-active/kustomization.yaml
python3 - "$work_dir/homelab/$manifest" "$work_dir/homelab/$mcp_manifest" <<'PY'
import os
import re
import sys
from pathlib import Path

def update_digest(path, component, variable):
    text = path.read_text()
    digest = os.environ[variable]
    if not re.fullmatch(r"sha256:[a-f0-9]{64}", digest):
        sys.exit(f"Invalid digest for {component}")
    image = re.escape(f"harbor.socrat.alchemmist.xyz/kosm/{component}")
    entry = rf"(?m)^(  - name: {image}\n    digest: )sha256:[a-f0-9]{{64}}$"
    text, count = re.subn(entry, lambda match: match[1] + digest, text)
    if count != 1:
        sys.exit(f"Expected exactly one pinned image for {component}")
    path.write_text(text)


manifest = Path(sys.argv[1])
update_digest(manifest, "controller", "CONTROLLER_DIGEST")
update_digest(manifest, "api", "API_DIGEST")
mcp_manifest = Path(sys.argv[2])
if "name: harbor.socrat.alchemmist.xyz/kosm/mcp" in mcp_manifest.read_text():
    update_digest(mcp_manifest, "mcp", "MCP_DIGEST")
PY

cd "$work_dir/homelab"
if git diff --quiet -- "$manifest" "$mcp_manifest"; then
  exit 0
fi
git add -- "$manifest" "$mcp_manifest"
git -c user.name=socrat-releaser -c user.email=socrat-releaser@users.noreply.github.com \
  commit -m 'chore(kosm): deploy images' -m "Source: ${GITHUB_REPOSITORY}@${GITHUB_SHA}"

source_head=$(git ls-remote --exit-code "https://github.com/${GITHUB_REPOSITORY}.git" refs/heads/main)
if [[ "${source_head%%$'\t'*}" != "$GITHUB_SHA" ]]; then
  echo "Skipping the release because Kosm main has advanced."
  exit 0
fi
git push origin HEAD:refs/heads/main
