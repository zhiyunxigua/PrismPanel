<script setup>
import { onBeforeUnmount, onMounted, ref, watch } from "vue";
import { basicSetup, EditorView } from "codemirror";
import { HighlightStyle, StreamLanguage, syntaxHighlighting } from "@codemirror/language";
import { Compartment, EditorState, Prec } from "@codemirror/state";
import { keymap } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { currentTheme } from "../../theme";

const props = defineProps({
  modelValue: { type: String, default: "" },
  disabled: { type: Boolean, default: false },
  filePath: { type: String, default: "" },
});
const emit = defineEmits(["update:modelValue", "save"]);
const host = ref(null);
let editor;
let applyingExternal = false;
let languageRequest = 0;
const editable = new Compartment();
const syntax = new Compartment();
const appearance = new Compartment();

// CodeMirror 自带的 defaultHighlightStyle 只适合浅色背景，暗色下需要单独一套高亮配色。
const darkHighlightStyle = HighlightStyle.define([
  { tag: tags.meta, color: "#9aa5a0" },
  { tag: tags.link, color: "#82aaff", textDecoration: "underline" },
  { tag: tags.heading, color: "#82aaff", textDecoration: "underline", fontWeight: "bold" },
  { tag: tags.emphasis, fontStyle: "italic" },
  { tag: tags.strong, fontWeight: "bold" },
  { tag: tags.strikethrough, textDecoration: "line-through" },
  { tag: tags.keyword, color: "#c792ea" },
  { tag: [tags.atom, tags.bool, tags.null, tags.url, tags.contentSeparator, tags.labelName], color: "#f0a868" },
  { tag: [tags.literal, tags.inserted], color: "#a5d6a7" },
  { tag: tags.string, color: "#a5d6a7" },
  { tag: tags.deleted, color: "#ff8a80" },
  { tag: [tags.regexp, tags.escape, tags.special(tags.string)], color: "#f0a868" },
  { tag: tags.definition(tags.variableName), color: "#82aaff" },
  { tag: tags.local(tags.variableName), color: "#d7b3ff" },
  { tag: [tags.typeName, tags.namespace, tags.className], color: "#ffcb6b" },
  { tag: [tags.special(tags.variableName), tags.macroName], color: "#89ddff" },
  { tag: [tags.propertyName, tags.definition(tags.propertyName)], color: "#89ddff" },
  { tag: tags.comment, color: "#8b9a91" },
  { tag: tags.invalid, color: "#ff6b6b" },
  { tag: tags.number, color: "#f0a868" },
  { tag: tags.operator, color: "#89ddff" },
  { tag: [tags.punctuation, tags.bracket], color: "#a8b3ac" },
  { tag: tags.tagName, color: "#ff8a80" },
  { tag: tags.attributeName, color: "#f0a868" },
  { tag: tags.attributeValue, color: "#a5d6a7" },
  { tag: tags.variableName, color: "#e6ece8" },
  { tag: tags.function(tags.variableName), color: "#82aaff" },
]);

const lightEditorTheme = EditorView.theme({
  "&": { color: "#20262c", backgroundColor: "#ffffff" },
  ".cm-content": { caretColor: "#20262c", padding: "7px 0" },
  ".cm-line": { padding: "0 10px 0 8px" },
  ".cm-gutters": {
    color: "#78827b",
    backgroundColor: "#f7f9f8",
    border: "none",
    borderRight: "1px solid #e4e8e5",
  },
  ".cm-lineNumbers .cm-gutterElement": { padding: "0 8px 0 10px" },
  ".cm-activeLine": { backgroundColor: "#f1f4f2" },
  ".cm-activeLineGutter": { backgroundColor: "#e8eee9", color: "#526057" },
  ".cm-selectionBackground": { backgroundColor: "rgba(37, 99, 168, 0.16)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground": {
    backgroundColor: "rgba(37, 99, 168, 0.22)",
  },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "#20262c" },
  ".cm-panels": { backgroundColor: "#f7f9f8", color: "#20262c" },
  ".cm-panels-top": { borderBottom: "1px solid #e4e8e5" },
  ".cm-panels-bottom": { borderTop: "1px solid #e4e8e5" },
  ".cm-searchMatch": {
    backgroundColor: "rgba(183, 137, 48, 0.22)",
    outline: "1px solid rgba(183, 137, 48, 0.45)",
  },
  ".cm-searchMatch.cm-searchMatch-selected": { backgroundColor: "rgba(183, 137, 48, 0.4)" },
  ".cm-selectionMatch": { backgroundColor: "rgba(37, 99, 168, 0.1)" },
  ".cm-matchingBracket, &.cm-focused .cm-matchingBracket": {
    backgroundColor: "rgba(45, 123, 87, 0.16)",
    outline: "1px solid rgba(45, 123, 87, 0.45)",
  },
  ".cm-nonmatchingBracket, &.cm-focused .cm-nonmatchingBracket": {
    backgroundColor: "rgba(184, 60, 53, 0.16)",
    outline: "1px solid rgba(184, 60, 53, 0.45)",
  },
  ".cm-tooltip": { backgroundColor: "#ffffff", color: "#20262c", border: "1px solid #dce2dd" },
  ".cm-tooltip-autocomplete > ul > li[aria-selected]": {
    backgroundColor: "#edf3f8",
    color: "#20262c",
  },
  ".cm-textfield": { backgroundColor: "#ffffff", color: "#20262c", borderColor: "#dce2dd" },
  ".cm-button": {
    backgroundColor: "#f1f4f2",
    color: "#20262c",
    backgroundImage: "none",
    borderColor: "#dce2dd",
  },
  ".cm-foldPlaceholder": {
    backgroundColor: "#edf2ef",
    borderColor: "#dce2dd",
    color: "#526057",
  },
});

const darkEditorTheme = EditorView.theme({
  "&": { color: "#e6ece8", backgroundColor: "#1e1e1e" },
  ".cm-content": { caretColor: "#e6ece8", padding: "7px 0" },
  ".cm-line": { padding: "0 10px 0 8px" },
  ".cm-gutters": {
    color: "#8b9a91",
    backgroundColor: "#191919",
    border: "none",
    borderRight: "1px solid #333333",
  },
  ".cm-lineNumbers .cm-gutterElement": { padding: "0 8px 0 10px" },
  ".cm-activeLine": { backgroundColor: "#2a2a2a" },
  ".cm-activeLineGutter": { backgroundColor: "#303030", color: "#c3cec7" },
  ".cm-selectionBackground": { backgroundColor: "rgba(64, 158, 255, 0.24)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground": {
    backgroundColor: "rgba(64, 158, 255, 0.32)",
  },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "#e6ece8" },
  ".cm-panels": { backgroundColor: "#2d2d2d", color: "#f5f5f5" },
  ".cm-panels-top": { borderBottom: "1px solid #3b3b3b" },
  ".cm-panels-bottom": { borderTop: "1px solid #3b3b3b" },
  ".cm-searchMatch": {
    backgroundColor: "rgba(255, 203, 107, 0.26)",
    outline: "1px solid rgba(255, 203, 107, 0.5)",
  },
  ".cm-searchMatch.cm-searchMatch-selected": { backgroundColor: "rgba(255, 203, 107, 0.45)" },
  ".cm-selectionMatch": { backgroundColor: "rgba(137, 221, 255, 0.16)" },
  ".cm-matchingBracket, &.cm-focused .cm-matchingBracket": {
    backgroundColor: "rgba(118, 181, 141, 0.26)",
    outline: "1px solid rgba(118, 181, 141, 0.55)",
  },
  ".cm-nonmatchingBracket, &.cm-focused .cm-nonmatchingBracket": {
    backgroundColor: "rgba(255, 107, 107, 0.24)",
    outline: "1px solid rgba(255, 107, 107, 0.55)",
  },
  ".cm-tooltip": { backgroundColor: "#2d2d2d", color: "#f5f5f5", border: "1px solid #4a4a4a" },
  ".cm-tooltip-autocomplete > ul > li[aria-selected]": {
    backgroundColor: "#263b52",
    color: "#ffffff",
  },
  ".cm-textfield": { backgroundColor: "#242424", color: "#f5f5f5", borderColor: "#4a4a4a" },
  ".cm-button": {
    backgroundColor: "#353535",
    color: "#f5f5f5",
    backgroundImage: "none",
    borderColor: "#4a4a4a",
  },
  ".cm-foldPlaceholder": {
    backgroundColor: "#353535",
    borderColor: "#4a4a4a",
    color: "#c3cec7",
  },
  ".cm-specialChar": { color: "#ff8a80" },
  ".cm-placeholder": { color: "#8b9a91" },
}, { dark: true });

const lightAppearance = [lightEditorTheme];
const darkAppearance = [darkEditorTheme, syntaxHighlighting(darkHighlightStyle)];

function appearanceFor(theme) {
  return theme === "dark" ? darkAppearance : lightAppearance;
}

onMounted(() => {
  editor = new EditorView({
    parent: host.value,
    state: EditorState.create({
      doc: props.modelValue,
      extensions: [
        basicSetup,
        editable.of(EditorView.editable.of(!props.disabled)),
        syntax.of([]),
        appearance.of(appearanceFor(currentTheme.value)),
        Prec.high(keymap.of([{
          key: "Mod-s",
          preventDefault: true,
          run: () => {
            emit("save");
            return true;
          },
        }])),
        EditorView.lineWrapping,
        EditorView.updateListener.of((update) => {
          if (update.docChanged && !applyingExternal) emit("update:modelValue", update.state.doc.toString());
        }),
      ],
    }),
  });
  configureLanguage(props.filePath);
});

watch(() => props.modelValue, (value) => {
  if (!editor || value === editor.state.doc.toString()) return;
  applyingExternal = true;
  editor.dispatch({ changes: { from: 0, to: editor.state.doc.length, insert: value } });
  applyingExternal = false;
});

watch(() => props.disabled, (value) => {
  if (editor) editor.dispatch({ effects: editable.reconfigure(EditorView.editable.of(!value)) });
});

watch(() => props.filePath, configureLanguage);

watch(currentTheme, (value) => {
  editor?.dispatch({ effects: appearance.reconfigure(appearanceFor(value)) });
});

onBeforeUnmount(() => {
  languageRequest += 1;
  editor?.destroy();
  editor = null;
});

async function configureLanguage(filePath) {
  const request = ++languageRequest;
  let extension = [];
  try {
    extension = await languageFor(filePath);
  } catch {
    extension = [];
  }
  if (editor && request === languageRequest) {
    editor.dispatch({ effects: syntax.reconfigure(extension) });
  }
}

async function languageFor(filePath) {
  const name = filePath.split("/").pop()?.toLowerCase() || "";
  const extension = name.includes(".") ? name.split(".").pop() : "";
  switch (extension) {
    case "json":
      return (await import("@codemirror/lang-json")).json();
    case "js":
    case "cjs":
    case "mjs":
    case "jsx":
      return (await import("@codemirror/lang-javascript")).javascript({ jsx: extension === "jsx" });
    case "ts":
    case "tsx":
      return (await import("@codemirror/lang-javascript")).javascript({
        typescript: true,
        jsx: extension === "tsx",
      });
    case "java":
      return (await import("@codemirror/lang-java")).java();
    case "md":
    case "markdown":
      return (await import("@codemirror/lang-markdown")).markdown();
    case "xml":
      return (await import("@codemirror/lang-xml")).xml();
    case "yml":
    case "yaml":
      return (await import("@codemirror/lang-yaml")).yaml();
    case "go":
      return StreamLanguage.define((await import("@codemirror/legacy-modes/mode/go")).go);
    case "sh":
    case "bash":
    case "zsh":
      return StreamLanguage.define((await import("@codemirror/legacy-modes/mode/shell")).shell);
    case "toml":
      return StreamLanguage.define((await import("@codemirror/legacy-modes/mode/toml")).toml);
    case "properties":
    case "ini":
    case "conf":
    case "cfg":
      return StreamLanguage.define((await import("@codemirror/legacy-modes/mode/properties")).properties);
    default:
      if (name === ".env" || name.startsWith(".env.")) {
        return StreamLanguage.define((await import("@codemirror/legacy-modes/mode/properties")).properties);
      }
      return [];
  }
}
</script>

<template><div ref="host" class="code-editor" /></template>

<style scoped>
.code-editor { min-height: 420px; border: 1px solid var(--app-border); background: var(--app-surface); }
.code-editor :deep(.cm-editor) { min-height: 420px; font-size: 13px; }
.code-editor :deep(.cm-scroller) { min-height: 420px; font-family: "Cascadia Code", "SFMono-Regular", Consolas, monospace; line-height: 1.5; }
.code-editor :deep(.cm-focused) { outline: 2px solid color-mix(in srgb, var(--el-color-primary) 24%, transparent); outline-offset: -1px; }
</style>
