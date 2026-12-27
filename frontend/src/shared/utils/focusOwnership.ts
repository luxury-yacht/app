const openers = new WeakMap<Element, HTMLElement>();

/**
 * Records what a popup was opened from, for one whose opener can't name it with
 * aria-controls. The popup still carries data-focus-portal-owner.
 */
export const setFocusPortalOwner = (portal: HTMLElement, opener: HTMLElement) => {
  openers.set(portal, opener);
};

// Portaled controls retain the region/modal ownership of their invoking control.
export const getFocusPortalOwner = (target: EventTarget | null): HTMLElement | null => {
  if (!(target instanceof Element)) {
    return null;
  }
  const portal = target.closest<HTMLElement>('[data-focus-portal-owner]');
  const opener = portal && openers.get(portal);
  if (opener) {
    return opener.isConnected ? opener : null;
  }
  const ownerId = portal?.dataset.focusPortalOwner;
  if (!ownerId) {
    return null;
  }
  return (
    Array.from(document.querySelectorAll<HTMLElement>('[aria-controls]')).find(
      (owner) => owner.getAttribute('aria-controls') === ownerId
    ) ?? null
  );
};

/** Whether the target is in a popup that was opened from inside root. */
export const isOwnedFocusPortalTarget = (root: HTMLElement, target: EventTarget | null) => {
  const owner = getFocusPortalOwner(target);
  return owner !== null && root.contains(owner);
};
