/// <reference path="../types/fresh.d.ts" />
// Fresh plugin starter for rexeditor (Phase 0 / Phase 2 scaffold).
// Copy or symlink this directory into ~/.config/fresh/plugins/rexeditor/.

const editor = getEditor();

registerHandler("rexeditor_status", () => {
  editor.setStatus("rexeditor: plugin active (Phase 0)");
});

editor.registerCommand(
  "rexeditor.status",
  "Show rexeditor plugin status",
  "rexeditor_status",
);
