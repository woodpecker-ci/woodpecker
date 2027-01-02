import { describe, expect, it } from 'vitest';

import { clampView, fitView, MAX_SCALE, MIN_SCALE, zoomView } from './viewport';

describe('fitView', () => {
  it('centers small content without enlarging it', () => {
    expect(fitView({ width: 100, height: 50 }, { width: 500, height: 250 }, 20)).toEqual({ x: 200, y: 100, scale: 1 });
  });

  it('shrinks content that does not fit', () => {
    expect(fitView({ width: 1000, height: 100 }, { width: 540, height: 250 }, 20)).toEqual({
      x: 20,
      y: 100,
      scale: 0.5,
    });
  });
});

describe('zoomView', () => {
  it('keeps the content below the pointer in place', () => {
    const view = zoomView({ x: 10, y: 20, scale: 1 }, 2, { x: 110, y: 70 });

    expect(view).toEqual({ x: -90, y: -30, scale: 2 });
  });

  it('limits the scale without moving the content', () => {
    const view = { x: 10, y: 20, scale: MAX_SCALE };
    expect(zoomView(view, 2, { x: 110, y: 70 })).toEqual(view);
    expect(zoomView(view, 0.0001, { x: 0, y: 0 }).scale).toBe(MIN_SCALE);
  });
});

describe('clampView', () => {
  it('keeps a part of the content visible', () => {
    const content = { width: 100, height: 100 };
    const frame = { width: 500, height: 500 };

    expect(clampView({ x: 900, y: -900, scale: 1 }, content, frame, 40)).toEqual({ x: 460, y: -60, scale: 1 });
    expect(clampView({ x: 30, y: 40, scale: 1 }, content, frame, 40)).toEqual({ x: 30, y: 40, scale: 1 });
  });
});
