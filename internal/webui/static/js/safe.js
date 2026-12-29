// Text safety (run by TestSafeJS): control, bidi and invisible characters
// (newline and tab excepted; so are ZWNJ and ZWJ, U+200C/U+200D, which
// emoji sequences and Persian or Indic words need). A prompt-injected agent could make a command
// read differently from what runs (Trojan Source); hub text is written by
// other people. No DOM here: a node test runs it.
// Function declarations only: they work before this module has run (a
// module evaluated earlier in an import cycle may call them).
// eslint-disable-next-line no-control-regex
function bad() { return /[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u200b\u200e\u200f\u2028\u2029\u202a-\u202e\u2060-\u2069\ufeff]/g; }
function str(s) { return String(s === undefined || s === null ? '' : s); }
// clean drops them (every text the page shows goes through it).
export function clean(s) { return str(s).replace(bad(), ''); }
// shown spells them out as \uXXXX (commands and tool input in approval
// cards: the person sees exactly what is there).
export function shown(s) { return str(s).replace(bad(), (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0')); }
// command is the raw command of a tool call's input (Bash's or codex's), or null.
export function command(input) {
  const c = input && input.command;
  if (typeof c === 'string') return c;
  if (Array.isArray(c) && c.every((x) => typeof x === 'string')) return c.join(' ');
  return null;
}
