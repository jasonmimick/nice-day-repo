// SPDX-License-Identifier: Apache-2.0
import js from '@eslint/js'
import globals from 'globals'
import reactHooks from 'eslint-plugin-react-hooks'
import tseslint from 'typescript-eslint'

export default tseslint.config(
  { ignores: ['dist', 'node_modules', 'src/api/schema.d.ts', 'screenshots'] },
  {
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    files: ['**/*.{ts,tsx}'],
    languageOptions: { ecmaVersion: 2022, globals: globals.browser },
    plugins: { 'react-hooks': reactHooks },
    rules: {
      ...reactHooks.configs.recommended.rules,
      'react-hooks/set-state-in-effect': 'off',
      'no-restricted-globals': ['error', { name: 'localStorage', message: 'No secrets or session state in web storage.' }, { name: 'sessionStorage', message: 'No secrets or session state in web storage.' }],
      'no-restricted-properties': ['error', { property: 'innerHTML' }, { property: 'outerHTML' }],
    },
  },
  {
    files: ['scripts/**/*.mjs', 'vite.config.ts', 'mock/**/*.ts'],
    languageOptions: { globals: { ...globals.node } },
  },
)
