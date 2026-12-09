import assert from 'node:assert/strict';
import test from 'node:test';

import { existingChannelBlob } from './verify-release-channels.mjs';

const repository = 'stellwerk-labs/homebrew-tap';
const file = 'Casks/octl.rb';
const metadata = {
  full_name: repository,
  private: false,
  archived: false,
  disabled: false,
  default_branch: 'main',
  permissions: { push: true },
};
const entry = {
  type: 'file',
  path: file,
  encoding: 'base64',
  // `printf 'hello\n' | git hash-object --stdin`
  sha: 'ce013625030ba8dba906f756967f9e9ca394464a',
  size: 6,
  content: 'aGVs\nbG8K\n',
};

test('preserves the exact existing blob bytes and Git object identity', () => {
  assert.deepEqual(existingChannelBlob(repository, file, metadata, entry), {
    content: 'aGVsbG8K',
    sha: entry.sha,
  });
});

test('refuses a private, mismatched, inactive or nonwritable channel', () => {
  for (const mismatch of [
    { full_name: 'example/homebrew-tap' },
    { private: true },
    { archived: true },
    { disabled: true },
    { default_branch: 'other' },
    { permissions: { push: false } },
  ]) {
    assert.throws(() => existingChannelBlob(repository, file, { ...metadata, ...mismatch }, entry), /write access/);
  }
});

test('refuses a mismatched path, encoding, length or Git object hash', () => {
  for (const mismatch of [
    { type: 'dir' },
    { path: 'Casks/other.rb' },
    { encoding: 'utf-8' },
    { size: 7 },
    { content: 'aGVsbG8K!' },
    { sha: '0'.repeat(40) },
  ]) {
    assert.throws(() => existingChannelBlob(repository, file, metadata, { ...entry, ...mismatch }), /Git blob/);
  }
});
