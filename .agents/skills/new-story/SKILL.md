---
name: new-story
description: Generate a Storybook story for a component using real components and project CSS classes, show design options for the user to pick from before production code changes, or look at existing stories in a browser to check how a component looks and responds
---

# New Story

`/new-story <ComponentPath>` (e.g. `frontend/src/ui/modals/MyModal.tsx`)
creates `<ComponentName>.stories.tsx` next to the component.

## Rules

1. Render the real component. Wrapper markup uses the project's real CSS
   classes; never approximate with inline styles.
2. Mock only data, never rendering: realistic props, and Go backend calls via
   `window.__storybookBackendOverrides` (installed by `frontend/.storybook/preview.ts`).
3. Before writing, read the component and every hook it uses to list the
   providers it needs instead of discovering them one crash at a time.
4. Reuse `frontend/.storybook/decorators/`: `SidebarProvidersDecorator`
   installs the app's full provider tree. Use it alone, or combine the single-provider ones:
   `AppearanceModeProviderDecorator`, `KeyboardProviderDecorator`,
   `KubeconfigProviderDecorator`, `ZoomProviderDecorator`.
5. Reuse backend mocks in `frontend/.storybook/mocks/` (`wailsBackendApp.ts`,
   `wailsBackendSettings.ts`).
6. A story that stays in the repo verifies production code; behavior and appearance
   changes belong in that code. [Design options](#design-options) are temporary and exempt
   from this rule, and may use mock markup, but their styles still go in a CSS file.
7. Cover the main states: default, loading, error, empty, and notable prop
   variations.

## Template

```tsx
/**
 * <file path>
 *
 * Storybook stories for the <ComponentName> component.
 */

import type { Meta, StoryObj } from '@storybook/react';
import <ComponentName> from './<ComponentName>';

const meta: Meta<typeof <ComponentName>> = {
  title: '<Category>/<ComponentName>',
  component: <ComponentName>,
  // decorators: [SidebarProvidersDecorator],
};

export default meta;
type Story = StoryObj<typeof <ComponentName>>;

/** Default state. */
export const Default: Story = {
  args: {
    // realistic props
  },
};
```

## Verification

1. Run `mise exec -- npm run typecheck --prefix frontend`.
2. [Open the story](#looking-at-stories) and look at every state. A story that typechecks can
   still crash on a missing provider or render nothing.

## Design options

When the user asks for a better design without saying exactly what it should be, or an icon
would look different, show options before changing production code, unless they tell you to
skip it.

1. Check [product decisions](../../../docs/product-decisions.md) for ideas already turned down.
2. Build two or three options that differ in structure, as temporary stories. Include the
   current design with its defects fixed.
3. Use realistic long values and the narrowest width the component gets, and give each option a
   dark and a light story. Storybook has no switch for that, and this works only with the
   theme provider, which `SidebarProvidersDecorator` includes:

   ```tsx
   import { applyBroadcastAppearanceModePreference } from '@core/settings/appPreferences';

   const inMode = (mode: 'dark' | 'light') => () => {
     applyBroadcastAppearanceModePreference(mode);
     return () => applyBroadcastAppearanceModePreference('system');
   };

   // meta: decorators: [AppearanceModeProviderDecorator]
   export const OptionADark: Story = { beforeEach: inMode('dark') };
   export const OptionALight: Story = { beforeEach: inMode('light') };
   ```

   Some Settings sections reload the preferences when they open, which undoes this. For those,
   also return the mode as `appearanceMode` from the story's `GetAppSettings` override.
4. Give the user the live stories, as below, with each option's trade-offs, and wait for a pick.
5. Build the pick in production code, delete the temporary stories, and say where the result
   differs from what they saw.

## Looking at stories

`mise exec -- npm run storybook --prefix frontend` serves them on port 6006.

- **When the user should look at something, let them use the live story.** Leave Storybook
  running and give them a link to each story, `http://localhost:6006/?path=/story/<id>`, with
  the IDs from `/index.json`. If the runtime has a browser pane, open the story there. Do not
  send screenshots instead, unless they ask: a picture cannot be hovered, clicked, or resized.
  Stop Storybook when they are done.
- Stories use fixture data instead of backend responses. A story is a browser preview, not
  native-app evidence. For a view with backend data, use the
  [native-check skill](../native-check/SKILL.md).
- Use whichever browser tool the runtime provides, such as the Claude desktop app's browser
  pane or a registered Playwright MCP server.
- For your own checks, use snapshots and DOM inspection for structure and interaction, and
  screenshots for layout and visual checks.
- Before reporting browser control unavailable, inspect the runtime's active tools and
  registered MCP servers, and say what you checked. In the Codex CLI, follow
  [codex-playwright](references/codex-playwright.md).
