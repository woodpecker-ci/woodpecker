export interface Size {
  width: number;
  height: number;
}

export interface Point {
  x: number;
  y: number;
}

// position of the content's top left corner inside of the frame, and its scale
export interface View extends Point {
  scale: number;
}

export const MIN_SCALE = 0.1;
export const MAX_SCALE = 2;

/**
 * Centers the content in the frame and shrinks it if it does not fit.
 */
export function fitView(content: Size, frame: Size, padding: number): View {
  const scale = Math.max(
    MIN_SCALE,
    Math.min(1, (frame.width - 2 * padding) / content.width, (frame.height - 2 * padding) / content.height),
  );
  return {
    x: (frame.width - content.width * scale) / 2,
    y: (frame.height - content.height * scale) / 2,
    scale,
  };
}

/**
 * Scales the view while the content below the given point of the frame stays in place.
 */
export function zoomView(view: View, factor: number, point: Point): View {
  const scale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, view.scale * factor));
  const ratio = scale / view.scale;
  return {
    x: point.x - (point.x - view.x) * ratio,
    y: point.y - (point.y - view.y) * ratio,
    scale,
  };
}

/**
 * Moves the view back if less than the given margin of the content is visible.
 */
export function clampView(view: View, content: Size, frame: Size, margin: number): View {
  const clamp = (position: number, contentSize: number, frameSize: number) =>
    Math.min(frameSize - margin, Math.max(margin - contentSize * view.scale, position));
  return {
    x: clamp(view.x, content.width, frame.width),
    y: clamp(view.y, content.height, frame.height),
    scale: view.scale,
  };
}
