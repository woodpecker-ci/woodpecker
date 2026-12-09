import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';

function composeServices(example, admin) {
  const output = execFileSync('docker', ['compose', '-p', 'woodpecker-docs', '-f', '-', 'config', '--format', 'json'], {
    input: example,
    encoding: 'utf8',
    env: {
      ...process.env,
      COMPOSE_DISABLE_ENV_FILE: '1',
      WOODPECKER_ADMIN: admin,
      WOODPECKER_HOST: 'https://ci.example.com',
      WOODPECKER_GITHUB_CLIENT: 'test-client',
      WOODPECKER_GITHUB_SECRET: 'test-client-secret',
      WOODPECKER_AGENT_SECRET: 'test-agent-secret',
    },
  });
  return JSON.parse(output).services;
}

for (const [version, directory] of [
  ['next', 'docs'],
  ['3.21', 'versioned_docs/version-3.21'],
]) {
  test(`${version} Docker Compose guide passes configured admin logins to the server`, () => {
    const path = `../${directory}/30-administration/05-installation/10-docker-compose.md`;
    const markdown = readFileSync(new URL(path, import.meta.url), 'utf8');
    const example = markdown.match(/^```yaml title="docker-compose\.yaml"\r?\n([\s\S]*?)^```$/m)?.[1];
    assert.ok(example, 'Docker Compose example is missing');

    const admins = 'alice,bob';
    const services = composeServices(example, admins);
    assert.equal(services['woodpecker-server'].environment.WOODPECKER_ADMIN, admins);
    assert.equal(services['woodpecker-agent'].environment.WOODPECKER_ADMIN, undefined);
    assert.equal(composeServices(example)['woodpecker-server'].environment.WOODPECKER_ADMIN || '', '');
  });
}
