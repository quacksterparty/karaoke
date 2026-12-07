// HTMX arrives from a plain <script defer> tag, so it is a global rather than
// an import. Only the bits the pages use are declared.

interface Window {
  htmx?: HtmxAPI;
}

declare const htmx: HtmxAPI;

interface HtmxAPI {
  trigger(element: Element, eventName: string): void;
}
