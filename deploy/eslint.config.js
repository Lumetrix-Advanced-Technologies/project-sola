// deploy/ is not an npm workspace, so the root `npm run lint` (packages, apps) does not reach it:
// `npx eslint --max-warnings=0 deploy` lints it with the frontend's TypeScript rules (the root eslint.config.js),
// and the k6 load scenarios (prod/load/*.js) with the recommended JavaScript rules and k6's globals — without that
// block ESLint matched them with no rules at all, and "eslint clean" meant nothing (review of beta E18).
import js from '@eslint/js'
import { defineConfig } from 'eslint/config'
import globals from 'globals'
import tseslint from 'typescript-eslint'

export default defineConfig(
  {
    files: ['**/*.ts'],
    extends: [js.configs.recommended, tseslint.configs.recommended],
    languageOptions: {
      ecmaVersion: 2023,
      sourceType: 'module',
      globals: { ...globals.node },
      parserOptions: { tsconfigRootDir: import.meta.dirname },
    },
    rules: {
      '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }],
      '@typescript-eslint/consistent-type-imports': ['error', { fixStyle: 'inline-type-imports' }],
    },
  },
  {
    // k6 scripts: ES modules run by k6's own runtime (Sobek), not node or a browser — only the globals k6 defines
    // (k6.io/docs/javascript-api: __ENV, __VU, __ITER, open, console); the k6 modules themselves are imports.
    files: ['prod/load/*.js'],
    extends: [js.configs.recommended],
    languageOptions: {
      ecmaVersion: 2023,
      sourceType: 'module',
      globals: { __ENV: 'readonly', __VU: 'readonly', __ITER: 'readonly', open: 'readonly', console: 'readonly' },
    },
    rules: {
      'no-unused-vars': ['error', { argsIgnorePattern: '^_', varsIgnorePattern: '^_', caughtErrorsIgnorePattern: '^_' }],
    },
  },
)
