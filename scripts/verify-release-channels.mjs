import { createHash } from 'node:crypto';
import { stat } from 'node:fs/promises';
import { join } from 'node:path';

const channels = [
  ['stellwerk-labs/homebrew-tap', 'Casks/octl.rb'],
  ['stellwerk-labs/scoop-bucket', 'octl.json'],
];

export function existingChannelBlob(repository, file, metadata, entry) {
  if (
    metadata.full_name !== repository ||
    metadata.private !== false ||
    metadata.archived !== false ||
    metadata.disabled !== false ||
    metadata.default_branch !== 'main' ||
    metadata.permissions?.push !== true
  ) {
    throw new Error(`GH_PAT must have write access to the active ${repository} channel`);
  }
  if (entry.type !== 'file' || entry.path !== file || entry.encoding !== 'base64' || typeof entry.content !== 'string') {
    throw new Error(`Expected an existing Git blob at ${repository}:${file}`);
  }

  const content = entry.content.replace(/\s/g, '');
  const bytes = Buffer.from(content, 'base64');
  const sha = createHash('sha1').update(`blob ${bytes.length}\0`).update(bytes).digest('hex');
  if (!bytes.length || bytes.toString('base64') !== content || bytes.length !== entry.size || sha !== entry.sha) {
    throw new Error(`Channel content does not match the existing Git blob at ${repository}:${file}`);
  }
  return { content, sha };
}

async function github(path, token, body) {
  const writing = body !== undefined;
  const method = writing ? 'POST' : 'GET';
  let response;
  try {
    response = await fetch(`https://api.github.com${path}`, {
      method,
      headers: {
        Accept: 'application/vnd.github+json',
        Authorization: `Bearer ${token}`,
        'Content-Type': 'application/json',
      },
      redirect: 'error',
      signal: AbortSignal.timeout(20_000),
      body: writing ? JSON.stringify(body) : undefined,
    });
  } catch {
    throw new Error(`GitHub ${method} ${path} failed`);
  }
  if (response.status !== (writing ? 201 : 200)) {
    throw new Error(`GitHub ${method} ${path} returned HTTP ${response.status}`);
  }
  return response.json();
}

export async function verifyRelease(_config, { options, cwd, nextRelease, logger }) {
  if (options.dryRun) return;

  const { GH_PAT, GITHUB_ACTIONS, GITHUB_REPOSITORY, GITHUB_EVENT_NAME, GITHUB_REF, GITHUB_SHA } = process.env;
  if (
    GITHUB_ACTIONS !== 'true' ||
    GITHUB_REPOSITORY !== 'stellwerk-labs/platform-orchestrator-cli' ||
    GITHUB_EVENT_NAME !== 'push' ||
    GITHUB_REF !== 'refs/heads/main' ||
    GITHUB_SHA !== nextRelease.gitHead
  ) {
    throw new Error('Stable channel verification requires the exact CLI Main push');
  }
  if (!GH_PAT) throw new Error('GH_PAT is required before assigning a stable CLI version');
  const { gitTag } = nextRelease;
  if (!/^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/.test(gitTag)) {
    throw new Error('Expected a canonical stable CLI version');
  }
  const notes = await stat(join(cwd, 'docs', 'releases', `${gitTag}.md`));
  if (!notes.isFile() || !notes.size) throw new Error(`Stable release notes are required for ${gitTag}`);

  const existing = [];
  for (const [repository, file] of channels) {
    const path = `/repos/${repository}`;
    const metadata = await github(path, GH_PAT);
    const entry = await github(`${path}/contents/${file}?ref=main`, GH_PAT);
    existing.push({ repository, ...existingChannelBlob(repository, file, metadata, entry) });
  }
  for (const { repository, content, sha } of existing) {
    const result = await github(`/repos/${repository}/git/blobs`, GH_PAT, { content, encoding: 'base64' });
    if (result.sha !== sha) throw new Error(`GitHub returned an unexpected blob SHA for ${repository}`);
    logger.log('Verified Contents write access to %s using existing blob %s', repository, sha);
  }
}
