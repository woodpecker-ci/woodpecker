import { playwright } from '@vitest/browser-playwright';
import { defineConfig, mergeConfig } from 'vitest/config';

import config from './vite.config.ts';

export default mergeConfig(
  config,
  defineConfig({
    optimizeDeps: {
      include: ['dompurify', 'marked', 'node-emoji', 'pinia', 'semver/functions/coerce', 'semver/functions/gt'],
    },
    test: {
      include: ['src/**/*.browser.ts'],
      browser: {
        enabled: true,
        headless: true,
        provider: playwright(),
        instances: [{ browser: 'chromium' }, { browser: 'firefox' }],
      },
    },
  }),
);
