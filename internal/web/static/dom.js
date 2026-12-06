// Tiny DOM helper shared by the stage modules. Text always goes in as
// textContent: nothing here parses markup.

export function el(tag, cls, text) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text != null) node.textContent = text;
  return node;
}
