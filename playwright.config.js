const { defineConfig } = require('@playwright/test');
module.exports = defineConfig({
  testDir: './tests/browser',
  use: { browserName: 'chromium', headless: true },
  reporter: process.env.CI ? [['list'], ['github']] : 'list',
});
