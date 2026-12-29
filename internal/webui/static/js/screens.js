// The screens: one module each, exported under its route's view name.
// A new screen adds one line here. The screen object (route, head, hash,
// rail, jump, tabs, cols, rows, cells, sig, previewRow, empty, sortable,
// sorts, preview, panel, panelBody, above, below, before, after, enter,
// actions, load, onEvent) is described in docs/guide/web.md, "Adding a
// screen".
export { default as home } from './home.js';
export { default as convs } from './conversations.js';
export { default as project } from './project.js';
export { default as accounts } from './accounts.js';
export { default as history } from './history.js';
export { default as harness } from './harness.js';
export { default as chat } from './chat.js';
export { default as changes } from './changes.js';
export { default as hub } from './hub.js';
export { default as settings } from './settings.js';
