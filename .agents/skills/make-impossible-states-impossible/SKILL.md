---
name: make-impossible-states-impossible
description: Eliminate representable-but-invalid Luxury Yacht states with discriminated unions, required identity, typed status, validated constructors, or one boundary chokepoint; use for "make impossible states impossible", boolean flag soup, contradictory nullable fields, incomplete object refs, or stringly state
---

# Make Impossible States Impossible

An **impossible state** is a value the types allow but the domain forbids:
`{ isLoading: true, error: "x" }`, an object ref with `kind` but no `clusterId`, or a
misspelled `status: string`. Change the representation so the compiler or a constructor
rejects the value, then delete the runtime check that used to catch it.

## Where to fix it

1. **In the type (preferred).** Make the bad value impossible to build.
2. **At one chokepoint,** only where a true boundary keeps the type loose. For object
   references that is `assertObjectRefHasRequiredIdentity`; the
   [shared resource model](../../../docs/architecture/shared-resource-model.md#frontend-reference-types)
   says which reference type each boundary carries. Never sprinkle per-caller
   `if (!ref.clusterId)` checks.

| Smell | Fix |
| --- | --- |
| Several booleans encoding one state | One `status` union (`useResourceInventoryTable.ts` derives `isEmpty` from it) |
| `{ error?; data? }` with exactly one set | A union with one shape per status |
| Nullable identity | Narrow once to `ResolvedObjectReference` or `ClusterObjectReference`; downstream code takes that type |
| `status: string`, `phase: string` | A literal union, with an exhaustive `switch` ending in `assertNever` |
| A hand-written copy of a Go string type | The enum Wails generates for it in `frontend/bindings`, with its `$zero` value handled (`costDisplay.ts`). To check a raw string against it, `backendEnumGuard` |
| `[key: string]: unknown` | Only at the external boundary; convert it immediately |
| Go: a string state | A defined type, with transitions guarded in one method (`clusterLifecycle.SetState`) |
| Go: a struct with invalid field combinations | Unexported fields and a constructor that rejects them; the zero value is valid or cannot be built |
| Go: a bool that selects behavior, or a missing sum type | One type per state, or a sealed interface with an exhaustive type switch |

## Workflow

1. Scope one frontend module, backend package, or type at a time.
2. List candidates with the greps below, and trace the contract before editing any type that
   crosses a boundary. Names are not contracts.
3. A grep match is a candidate. For each, find where the value is built and say whether any code
   can produce the invalid one today or only the type allows it. Drop a match the domain allows.
4. Present a ranked list like the [improve skill](../improve/SKILL.md), those that can happen
   today first, each with the invalid value and the proposed representation. Let the user pick.
5. Test first: pin that invalid construction is rejected, or that consumers handle each
   variant. Change the type, let the compiler list the consumers, then delete the guards and
   branches it made unreachable.

Never widen a type to silence the compiler, and never guess `clusterId` or a GVK to satisfy a
tighter one. A runtime behavior change needs its own test that names it.

## Audit greps

```bash
# Several boolean state flags near each other
rg -n -g '*.ts' -g '*.tsx' \
  "is(Loading|Error|Fetching|Empty|Ready|Connected|Pending|Stopping)\b\s*[:?]" \
  frontend/src | rg -v "\.(test|stories)\."

# String states that should be literal unions
rg -n -g '*.ts' -g '*.tsx' "(status|phase|state):\s*string\b" frontend/src

# Go string states
rg -n -g '*.go' "type\s+\w*(State|Status|Phase|Lifecycle)\s+string" backend
```
