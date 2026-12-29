---
name: improve
description: Scan the Go backend or the React/TypeScript frontend for security, stability, performance, and simplicity problems and present up to 5 ranked findings to choose from; also use to simplify code that works but is hard to read or maintain, without changing its behavior
---

# Improve

Scan one layer, present up to 5 concrete findings ranked security >
stability > performance > simplicity, wait for the user to pick one (or ask for
a rescan of another area), then fix only what they pick. Never pad the list: when fewer
hold up, say how many files you scanned and present those.

When the user asks to simplify code instead of looking for problems, skip the scan and
follow [simplification](references/simplification.md).

`/improve <backend|frontend> [area]` takes an optional focus area; without one,
scan the layer broadly. If the request does not make the layer clear, ask.

## Scan

Read the layer's checklist, [backend](references/backend.md) or
[frontend](references/frontend.md), and check its tiers in order. With `[area]`,
limit discovery to that package, module, or directory. Otherwise sample 8-12
files, weighted toward recent git activity (fresh churn often harbors fresh
bugs) or high line counts.

For each finding, note its effects on the other layer.

## Check each candidate

A checklist match is a candidate, not a finding. Before presenting it:

- Trace it in the code to what triggers it: the input, state, or event, and the path from there
  to the failure. For performance, show that the path runs often or on large data. For
  simplicity, show what the code costs a reader or the next change.
- Look for what already prevents it: a caller's guard, a type, a test, or a comment or doc that
  makes it deliberate.
- Drop it when you cannot find a trigger. When one part stays unchecked, say which.

## Present

List findings in priority order, then by impact within a tier:

```
N. **[SECURITY|STABILITY|PERFORMANCE|SIMPLICITY] Category — file:line**
   One-line description of the issue.
   Trigger: What makes it happen, or for simplicity what it costs.
   Impact: What goes wrong then / what improves.
   [Cross-boundary: effect on the other layer, if any]
```

Then ask: **"Which one should we fix? (pick a number, or say 'rescan' for a
different area)"**

## Fix

- Read the full context around the issue. When a function signature, response
  shape, component's props, or hook's return type changes, update every caller
  or consumer.
- For a simplicity finding, follow [simplification](references/simplification.md).
- A fix that crosses into the other layer changes both together; read that
  layer's owning guidance first.

## Do not

- Report style-only issues (formatting, import order, or a name that is only a matter of taste).
- Propose comments, documentation, JSDoc, or type annotations as an improvement.
- Flag intentional patterns documented in AGENTS.md or owning docs, or
  consolidations recorded in the
  [settled findings](../app-review/references/settled-findings.md).
- Present a large-scale refactor as one finding; break it down.
- Change dependencies without strong justification (CVE, bug).
