---
name: code-simplification
description: Simplifies code for clarity. Use when refactoring code for clarity without changing behavior. Use when code works but is harder to read, maintain, or extend than it should be. Use when reviewing code that has accumulated unnecessary complexity.
---

# Code Simplification

Adapted from the
[Claude Code Simplifier plugin](https://github.com/anthropics/claude-plugins-official/blob/main/plugins/code-simplifier/agents/code-simplifier.md).

Reduce complexity without changing behavior. The goal is faster comprehension, not fewer
lines.

Default to recently modified code. For a repository-wide effort, use the
[app-review skill](../app-review/SKILL.md) to choose the areas first. Leave alone code that is
already clear, code you do not yet understand, a hot path where the simpler form is
measurably slower, and a module about to be rewritten.

## Rules

1. **Same behavior:** same output, errors, side effects, and ordering. Existing tests pass
   unmodified; needing to change one means the behavior probably changed.
2. **Understand it first.** Know the callers, edge and error paths, tests, and why it was
   written this way (`git blame`). Much complexity has no reason left, but check.
3. **Follow the neighboring code** in style, naming, and error handling.
4. **Do not over-simplify.** Keep a helper that names a concept and an abstraction that
   serves tests or real extension. Remove one that only might be useful later.
5. **One change at a time,** with focused tests after each, separate from features and fixes.
   Past about 500 touched lines, use a codemod or script instead of hand edits.
6. **Keep the result only if it is easier to understand.** Not every attempt succeeds.

## Signals

- Three or more levels of nesting, nested ternaries, or a function with several
  responsibilities.
- Boolean flag parameters, or the same condition or block repeated in several places.
- Names that are generic, abbreviated, or wrong about what the code does.
- Comments that restate the code. Keep the ones that explain why.
- Dead branches, unused code, redundant type assertions, and wrappers that add nothing.
- Prop drilling is a judgment call: flag it, do not refactor it.

Check cognitive complexity as `docs/frontend/sonar.md` describes, and leave no dead code
behind.
