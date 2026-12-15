// The screens: one module each, exported under its route's view name.
// A new screen adds one line here. A screen is an object:
//   route(parts) → its route, or nothing when the hash is not its own
//   head() → the page header; tabs(), above(), below() → optional parts
//   preview() → whether it has the preview pane
//   panel() → whether the route shows panelBody() instead of a table
//   cols(), rows(), sortable() → the table
//   before(), after() → run around each render of the main area
//   cells(r), sig(r), previewRow(r), empty() → its own row kinds (else
//   the table's conversation and window rows)
//   hash → where its rail item and jump go
//   rail → { label, icon, order, section: 'top' (above the projects) or
//   'system', module (shown only when that module is on), badge() }
//   jump → { key (g then key), label (the palette's "go: label"), icon,
//   order }; nav.js checks that no two screens take one key
export { default as home } from './home.js';
export { default as convs } from './conversations.js';
export { default as project } from './project.js';
export { default as accounts } from './accounts.js';
export { default as history } from './history.js';
