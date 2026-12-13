export interface GridLayout {
  cols: number;
  rowH: number;
}

// Keep the first visible item and the fractional offset into its row when
// resizing changes the number of columns or the measured poster height.
export function reflowScrollTop(
  scrollTop: number,
  previous: GridLayout,
  next: GridLayout,
  padding: number
): number {
  if (scrollTop <= padding) return scrollTop;
  const rowPosition = (scrollTop - padding) / previous.rowH;
  const row = Math.floor(rowPosition);
  const item = row * previous.cols;
  return padding + (Math.floor(item / next.cols) + rowPosition - row) * next.rowH;
}

// Keep the automatic density until the user picks a column count. A narrow
// drawer may temporarily leave room for just one poster.
export function gridColumns(width: number, preference: number) {
  const max = Math.max(1, Math.floor((width + 20) / 180));
  const min = Math.min(max, 2);
  return { min, max, cols: Math.max(min, Math.min(max, preference || max)) };
}

export function posterSource(url: string, width: number, scale: number) {
  if (!url || width <= 0) return url;
  const pixels = width * Math.min(2, scale);
  return pixels > 680 ? url + "?w=960" : pixels > 360 ? url + "?w=640" : url;
}
