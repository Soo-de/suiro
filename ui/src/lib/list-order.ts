let remembered: string[] = [];

/** Keeps the order the Environments list last showed, for other places that list the same environments. */
export function rememberListOrder(names: string[]): void {
  remembered = names;
}

/**
 * `items` in the remembered list order; names it does not know follow in their given order. Without a
 * remembered order (the list was never opened) the given order stays.
 */
export function inListOrder<T extends { name: string }>(items: T[]): T[] {
  const place = new Map(remembered.map((name, i) => [name, i]));
  const rank = (item: T) => place.get(item.name) ?? remembered.length;
  // Array.prototype.sort is stable, so unknown names keep their order.
  return [...items].sort((a, b) => rank(a) - rank(b));
}
