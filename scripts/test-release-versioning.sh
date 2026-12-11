#!/usr/bin/env sh
# Run inside the pinned semantic-release action image, with no network or secrets.
set -eu

fixture=$(mktemp -d)
trap 'rm -r "$fixture"' EXIT
git init --bare -b main "$fixture/remote.git" >/dev/null
git init -b main "$fixture/work" >/dev/null
cd "$fixture/work"
git config user.name 'Release fixture'
git config user.email 'release-fixture@example.invalid'
git config commit.gpgsign false
git remote add origin "$fixture/remote.git"
cp /checkout/.releaserc.json .releaserc.json
# Keep version policy and test actual tag creation in the disposable repository.
node -e 'const fs = require("node:fs"); const p = ".releaserc.json"; const c = JSON.parse(fs.readFileSync(p)); c.plugins = c.plugins.slice(0, 1); fs.writeFileSync(p, JSON.stringify(c));'
git add .releaserc.json
git commit -qm 'chore: initial fixture'
git tag v1.2.1
git push -qu origin main --tags

release() {
  /action/node_modules/.bin/semantic-release --no-ci --repository-url "$fixture/remote.git" "$@"
}

verify_version() {
  test "$(git rev-parse HEAD)" = "$(git --git-dir="$fixture/remote.git" rev-parse "refs/tags/$1")"
  # shellcheck source=outputs.sh
  . /action/outputs.sh
  test "$(release_version_at_head)" = "$1"
}

git commit --allow-empty -qm 'feat(modules)!: publish immutable versions'
git push -q origin main
release
verify_version v2.0.0

git commit --allow-empty -qm 'feat: extend commands'
git push -q origin main
release
verify_version v2.1.0

git commit --allow-empty -qm 'fix: correct a command'
git push -q origin main
release
verify_version v2.1.1

git commit --allow-empty -qm 'ci: register CLI v2.6.1 recovery [skip release]'
git push -q origin main
cp /checkout/.releaserc.json .releaserc.json
mkdir -p scripts
cp /checkout/scripts/verify-release-channels.mjs scripts/
release
test -z "$(release_version_at_head)"
test -z "$(git ls-remote --tags origin refs/tags/v2.1.2)"
echo 'PASS: semantic-release assigns major/minor/patch tags and honors skip, without a release publisher.'

git commit --allow-empty -qm 'feat: exercise the release credential gate'
git push -q origin main
release --dry-run > "$fixture/dry-run.log" 2>&1
grep 'Skip v2.2.0 tag creation in dry-run mode' "$fixture/dry-run.log"
if env -u GH_PAT GITHUB_ACTIONS=true GITHUB_REPOSITORY=stellwerk-labs/platform-orchestrator-cli \
  GITHUB_EVENT_NAME=push GITHUB_REF=refs/heads/main GITHUB_SHA="$(git rev-parse HEAD)" \
  /action/node_modules/.bin/semantic-release --no-ci --repository-url "$fixture/remote.git" \
  > "$fixture/denied.log" 2>&1; then
  echo 'Expected the real analyzer to stop before tag creation' >&2
  exit 1
fi
grep 'GH_PAT is required before assigning a stable CLI version' "$fixture/denied.log"
test -z "$(release_version_at_head)"
test -z "$(git ls-remote --tags origin refs/tags/v2.2.0)"
echo 'PASS: dry-run and a denied main release leave the stable tag unallocated.'
