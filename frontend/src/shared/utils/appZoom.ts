export const getAppZoomFactor = (): number => {
  if (typeof document === 'undefined') {
    return 1;
  }
  const parsed = Number.parseFloat(
    getComputedStyle(document.documentElement).getPropertyValue('--app-zoom-factor')
  );
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 1;
};

/**
 * getBoundingClientRect() reports viewport pixels, but everything inside the zoomed body is laid
 * out in CSS pixels that the app zoom scales. Returns an element's rect in those CSS pixels, the
 * space to compare with clientWidth/scrollTop or to position content inside the body.
 */
export const readAppContentRect = (element: Element, zoom = getAppZoomFactor()): DOMRect => {
  const rect = element.getBoundingClientRect();
  return new DOMRect(rect.left / zoom, rect.top / zoom, rect.width / zoom, rect.height / zoom);
};

/** Where a pointer event's client position falls in an element, in those same CSS pixels. */
export const pointInAppElement = (
  clientX: number,
  clientY: number,
  element: Element,
  zoom = getAppZoomFactor()
): { x: number; y: number } => {
  const rect = element.getBoundingClientRect();
  return { x: (clientX - rect.left) / zoom, y: (clientY - rect.top) / zoom };
};
