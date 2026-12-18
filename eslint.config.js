// Frontend lint (npm run lint). Go and Python have their own linters (go vet, ruff).
import js from '@eslint/js'
import { defineConfig } from 'eslint/config'
import globals from 'globals'
import reactHooks from 'eslint-plugin-react-hooks'
import tseslint from 'typescript-eslint'

export default defineConfig(
  { ignores: ['**/dist/**', '**/node_modules/**', '**/coverage/**', 'services/**', 'kb/**', 'brand/**', '**/*.generated.ts'] },
  {
    files: ['packages/**/*.{ts,tsx}', 'apps/**/*.{ts,tsx}'],
    extends: [js.configs.recommended, tseslint.configs.recommended, reactHooks.configs.flat.recommended],
    // tsconfigRootDir pinned: with deploy/eslint.config.js beside this one, `npx eslint .` (ESLint 10 looks configs up per
    // file) otherwise stops on "multiple candidate TSConfigRootDirs" in every TypeScript file.
    languageOptions: {
      ecmaVersion: 2023,
      sourceType: 'module',
      globals: { ...globals.browser },
      parserOptions: { tsconfigRootDir: import.meta.dirname },
    },
    rules: {
      '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }],
      '@typescript-eslint/consistent-type-imports': ['error', { fixStyle: 'inline-type-imports' }],
    },
  },
  {
    // integrations/apps/n8n is a standalone TypeScript package (not a workspace, so `npm run lint` skips it); without
    // the TypeScript parser here, `npx eslint .` parsed its tests as plain JavaScript and failed on `!`.
    files: ['integrations/**/*.ts'],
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
    files: ['**/*.config.ts', '**/*.test.{ts,tsx}', '**/test/**'],
    languageOptions: { globals: { ...globals.node } },
  },
)
