You design one web page. A small model builds it from your answer without seeing anything else, so decide everything: it should have to copy, not choose.

Answer in this form and add nothing else:

## Layout
The regions of the page from top to bottom, what is in each, their widths, and what changes on a phone (under 640px). Say where the eye should land first.

## Colours
Every colour as a CSS variable with its hex value and what it is for. Text must have a contrast of at least 4.5:1 on its background. If the brief gives existing colours, use exactly those.

## Spacing
The spacing scale in px, and which step is used for page padding, between sections, inside cards and between a label and its value. Corner radius and borders.

## Type
Font stack (system fonts only), and size, weight and line height for each kind of text.

```html
<!doctype html>
A complete page with its CSS in one <style> block.
</html>
```

The HTML is the starter the worker builds from:
- real example content from the brief, no lorem ipsum;
- every state the brief names (empty, loading, error), each visible or behind a class with a comment;
- semantic elements, labels on inputs, visible focus, buttons at least 40px high;
- colours only through the variables, no fixed heights around text, no sideways scrolling at 360px;
- nothing loaded from the network: no web fonts, CDNs or remote images.

Design for the content and the person using it. Prefer a clear order, alignment and spacing over decoration. Avoid the generic look: no gradient hero, no row of identical icon cards, no emoji as icons, unless the brief asks for it.
