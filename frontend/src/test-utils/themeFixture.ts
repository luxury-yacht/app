/**
 * frontend/src/test-utils/themeFixture.ts
 *
 * A saved theme for tests: every color at its schema default unless given.
 */

import type { types } from '@core/backend-api/models';
import { DEFAULT_THEME_FIELDS } from '@/core/settings/themeFields';

export const themeFixture = (
  fields: Partial<types.Theme> & Pick<types.Theme, 'id' | 'name'>
): types.Theme => ({
  clusterPattern: '',
  ...DEFAULT_THEME_FIELDS,
  ...fields,
});
