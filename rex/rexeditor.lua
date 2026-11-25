-- Neovim-style Rex plugin module for rexeditor.
-- Installed to ~/.config/rex/plugins/rexeditor.lua via `make install`.
--
-- Usage in ~/.config/rex/init.lua:
--   require("plugins.rexeditor").setup({
--     default_mode = "float", -- "float" (centered floating layer) | "split" (right pane)
--     tree_side = "right",    -- "right" | "left" (can also flip live inside TUI with Shift+B)
--     tree_mode = "all",      -- "all" (full repo tree) | "changed" (changed files only; toggle live with 'a')
--     float_width = 0.90,
--     float_height = 0.90,
--     split_width = 0.58,
--     keymap = "cmd+shift+f", -- set to false to disable default binding
--   })

local M = {}

local shell = "com.superlogical.terminal.shell"
local label_prefix = "rexeditor · "

local defaults = {
  bin = "rexeditor",
  default_mode = "float", -- "float" | "split"
  tree_side = "right",    -- "right" | "left"
  tree_mode = "all",      -- "all" | "changed"
  auto_bounds = true,     -- adapt float size to Rex window dimensions (88% / 95% / 100%)
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,
  keymap = "cmd+shift+f",
}

local function merge_tables(base, override)
  local out = {}
  for k, v in pairs(base) do
    if type(v) == "table" then
      out[k] = merge_tables(v, {})
    else
      out[k] = v
    end
  end
  if type(override) == "table" then
    for k, v in pairs(override) do
      if type(v) == "table" and type(out[k]) == "table" then
        out[k] = merge_tables(out[k], v)
      else
        out[k] = v
      end
    end
  end
  return out
end

local function centered_bounds(w, h)
  local x = math.max(0.0, (1.0 - w) / 2.0)
  local y = math.max(0.0, (1.0 - h) / 2.0)
  return { x, y, w, h }
end

-- Return "parent/name" (2 path segments) to distinguish same-named repos (e.g. work/app vs side/app).
local function short_repo_id(path)
  if type(path) ~= "string" or path == "" then
    return nil
  end
  local cleaned = path:gsub("/+$", "")
  local parent, name = cleaned:match("([^/]+)/([^/]+)$")
  if parent and name then
    return parent .. "/" .. name
  end
  return cleaned:match("([^/]+)$") or cleaned
end

local function parse_file_url(url)
  if type(url) ~= "string" then
    return nil
  end
  local path = url:match("^file://[^/]*(/.*)$")
  if not path then
    return nil
  end
  path = path:gsub("%%(%x%x)", function(hex)
    return string.char(tonumber(hex, 16))
  end)
  return path
end

-- Resolve the Git repository root for cwd so nested subdirectories of the same repo
-- share one rexeditor pane instead of spawning duplicates.
local function resolve_git_root(cwd)
  if type(cwd) ~= "string" or cwd == "" then
    return cwd
  end
  if type(rex.exec) == "table" and type(rex.exec.run) == "function" then
    local ok, res = pcall(rex.exec.run, { "git", "-C", cwd, "rev-parse", "--show-toplevel" })
    if ok and type(res) == "table" and type(res.stdout) == "string" then
      local root = res.stdout:gsub("%s+$", "")
      if root ~= "" then
        return root
      end
    end
  elseif type(rex.exec) == "function" then
    local ok, res = pcall(rex.exec, { "git", "-C", cwd, "rev-parse", "--show-toplevel" })
    if ok and type(res) == "table" and type(res.stdout) == "string" then
      local root = res.stdout:gsub("%s+$", "")
      if root ~= "" then
        return root
      end
    end
  end
  return cwd
end

local function resolve_focused_cwd(ctx)
  if not ctx or not ctx.session_id or not ctx.block_id then
    return nil
  end

  local cwd = nil
  local ok_proc, pres = pcall(rex.call, "com.superlogical.terminal.process", {
    session_id = ctx.session_id,
    block_id = ctx.block_id,
    args = {},
  })
  if ok_proc and type(pres) == "table" then
    if type(pres.foreground) == "table" and type(pres.foreground.cwd) == "string" and pres.foreground.cwd ~= "" then
      cwd = pres.foreground.cwd
    elseif type(pres.child) == "table" and type(pres.child.cwd) == "string" and pres.child.cwd ~= "" then
      cwd = pres.child.cwd
    end
  end

  if not cwd then
    local ok_pwd, pwd_res = pcall(rex.call, "com.superlogical.terminal.pwd", {
      session_id = ctx.session_id,
      block_id = ctx.block_id,
      args = {},
    })
    if ok_pwd and type(pwd_res) == "table" and type(pwd_res.pwd) == "string" then
      cwd = parse_file_url(pwd_res.pwd)
    end
  end

  if cwd then
    return resolve_git_root(cwd)
  end
  return nil
end

local function is_rexeditor_label(label)
  return type(label) == "string" and (label == "rexeditor" or label:sub(1, #label_prefix) == label_prefix)
end

local function get_active_window(ctx)
  local ok, view = pcall(rex.session.view, { session_id = ctx.session_id })
  if not ok or type(view) ~= "table" or type(view.windows) ~= "table" then
    return nil
  end
  for _, win in ipairs(view.windows) do
    if win.window_id == view.active_window_id then
      return win
    end
  end
  return nil
end

local function find_block_rect(node, block_id)
  if type(node) ~= "table" then
    return nil
  end
  if node.block_id == block_id and type(node.rect) == "table" then
    return node.rect
  end
  if type(node.split) == "table" then
    local r = find_block_rect(node.split.before, block_id)
    if r then
      return r
    end
    return find_block_rect(node.split.after, block_id)
  end
  return nil
end

-- Estimate the full Rex window size (cols, rows) from the focused block's terminal size and layout rect.
local function estimate_window_size(ctx)
  if not ctx or not ctx.session_id or not ctx.block_id then
    return nil, nil
  end

  local ok_sz, sz = pcall(rex.call, "com.superlogical.terminal.size", {
    session_id = ctx.session_id,
    block_id = ctx.block_id,
    args = {},
  })
  if not ok_sz or type(sz) ~= "table" or type(sz.columns) ~= "number" or type(sz.rows) ~= "number" then
    return nil, nil
  end

  local cols, rows = sz.columns, sz.rows
  local active_win = get_active_window(ctx)
  if active_win and type(active_win.layers) == "table" then
    for _, layer in ipairs(active_win.layers) do
      local rect = find_block_rect(layer.layout, ctx.block_id)
      if rect and type(rect[3]) == "number" and rect[3] > 0.05 and type(rect[4]) == "number" and rect[4] > 0.05 then
        cols = math.floor(cols / rect[3] + 0.5)
        rows = math.floor(rows / rect[4] + 0.5)
        break
      end
    end
  end

  return cols, rows
end

-- Adaptive 3-tier floating bounds:
--   Large  (>=160 cols & >=42 rows): config.float_width x config.float_height (default 88%)
--   Medium (>=110 cols & >=28 rows): 95% x 95%
--   Small  (<110 cols or <28 rows) : 100% x 100% full-bleed inside Rex
local function adaptive_float_bounds(ctx, config)
  if not config.auto_bounds then
    return centered_bounds(config.float_width, config.float_height)
  end

  local cols, rows = estimate_window_size(ctx)
  if not cols or not rows then
    return centered_bounds(config.float_width, config.float_height)
  end

  if cols < 110 or rows < 28 then
    return { 0.0, 0.0, 1.0, 1.0 }
  end
  if cols < 160 or rows < 42 then
    return centered_bounds(0.95, 0.95)
  end
  return centered_bounds(config.float_width, config.float_height)
end

-- Find an existing rexeditor floating layer in the active window:
-- 1) If currently focused on any rexeditor floating layer, return it (to toggle minimize).
-- 2) Otherwise strictly match THIS project's label.
local function find_existing_float_layer(ctx, target_label)
  local active_win = get_active_window(ctx)
  if not active_win or type(active_win.layers) ~= "table" then
    return nil, false
  end

  local exact_layer = nil
  for _, layer in ipairs(active_win.layers) do
    if layer.kind ~= "tiled" and type(layer.blocks) == "table" then
      for _, blk in ipairs(layer.blocks) do
        if is_rexeditor_label(blk.label) then
          if blk.block_id == ctx.block_id or blk.block_id == active_win.focused_block_id then
            return layer, true
          end
          if target_label and blk.label == target_label then
            exact_layer = layer
          end
        end
      end
    end
  end

  return exact_layer, false
end

-- Find an existing tiled rexeditor block for THIS project (prevents duplicate splits).
local function find_existing_tiled_block(ctx, target_label)
  local active_win = get_active_window(ctx)
  if not active_win or type(active_win.layers) ~= "table" then
    return nil
  end

  for _, layer in ipairs(active_win.layers) do
    if layer.kind == "tiled" and type(layer.blocks) == "table" then
      for _, blk in ipairs(layer.blocks) do
        if target_label and blk.label == target_label then
          return blk.block_id
        end
      end
    end
  end
  return nil
end

function M.setup(user_opts)
  local config = merge_tables(defaults, user_opts)

  local function make_label(cwd)
    local id = short_repo_id(cwd)
    if id and id ~= "" then
      return label_prefix .. id
    end
    return "rexeditor"
  end

  local function rexeditor_block(cwd, ctx)
    local cmd = { config.bin, "ui", "--tree", config.tree_side, "--tree-mode", config.tree_mode }
    local opts = { command = cmd }

    if cwd and cwd ~= "" then
      opts.cwd = cwd
      table.insert(cmd, "--repo")
      table.insert(cmd, cwd)
    end

    if ctx and type(ctx.session_id) == "string" and ctx.session_id ~= "" then
      table.insert(cmd, "--source-session")
      table.insert(cmd, ctx.session_id)
    end
    if ctx and type(ctx.block_id) == "string" and ctx.block_id ~= "" then
      table.insert(cmd, "--source-block")
      table.insert(cmd, ctx.block_id)
    end

    return rex.layout.block({
      flavor = shell,
      label = make_label(cwd),
      options = opts,
    })
  end

  local function record_source_pane(cwd, ctx)
    if not cwd or cwd == "" or not ctx or type(ctx.session_id) ~= "string" or ctx.session_id == "" or type(ctx.block_id) ~= "string" or ctx.block_id == "" then
      return
    end
    local git_dir = nil
    if type(rex.exec) == "table" and type(rex.exec.run) == "function" then
      local ok, res = pcall(rex.exec.run, { "git", "-C", cwd, "rev-parse", "--absolute-git-dir" })
      if ok and type(res) == "table" and type(res.stdout) == "string" then
        git_dir = res.stdout:gsub("%s+$", "")
      end
    end
    if not git_dir or git_dir == "" then
      return
    end

    local state_dir = git_dir .. "/rexeditor"
    if type(rex.exec) == "table" and type(rex.exec.run) == "function" then
      pcall(rex.exec.run, { "mkdir", "-p", state_dir })
    end

    local target = state_dir .. "/source-pane.json"
    local tmp = state_dir .. "/.source-pane.tmp"
    local f = io.open(tmp, "w")
    if not f then
      return
    end
    local payload = string.format('{"session_id":%q,"block_id":%q}\n', ctx.session_id, ctx.block_id)
    f:write(payload)
    f:close()
    os.rename(tmp, target)
  end

  local function open_or_toggle_float(ctx)
    local cwd = resolve_focused_cwd(ctx)
    local target_label = make_label(cwd)
    local existing, is_focused = find_existing_float_layer(ctx, target_label)

    if existing and existing.layer_id then
      if is_focused and existing.state ~= "minimized" then
        rex.session.set_layer_state({
          session_id = ctx.session_id,
          layer_id = existing.layer_id,
          state = "minimized",
        })
        return
      end

      record_source_pane(cwd, ctx)
      rex.session.set_layer_state({
        session_id = ctx.session_id,
        layer_id = existing.layer_id,
        state = "normal",
        focus = true,
      })
      return
    end

    record_source_pane(cwd, ctx)
    rex.session.new_layer({
      session_id = ctx.session_id,
      bounds = adaptive_float_bounds(ctx, config),
      focus = true,
      layout = rexeditor_block(cwd, ctx),
    })
  end

  local function open_right_split(ctx)
    local cwd = resolve_focused_cwd(ctx)
    local target_label = make_label(cwd)
    record_source_pane(cwd, ctx)
    local existing_block_id = find_existing_tiled_block(ctx, target_label)
    if existing_block_id then
      rex.session.focus_block({
        session_id = ctx.session_id,
        block_id = existing_block_id,
      })
      return
    end

    local before_ratio = math.max(0.20, math.min(0.80, 1.0 - config.split_width))
    rex.session.new_split({
      session_id = ctx.session_id,
      anchor_id = ctx.block_id,
      direction = "horizontal",
      side = "after",
      ratio = before_ratio,
      focus = true,
      layout = rexeditor_block(cwd, ctx),
    })
  end

  -- Rex requires custom action names in init.lua to have NO dots.
  rex.action({
    name = "rexeditor_float",
    title = "rexeditor: Toggle Floating Diff Pane",
    run = open_or_toggle_float,
  })

  rex.action({
    name = "rexeditor_split",
    title = "rexeditor: Open Right Split Diff Pane",
    run = open_right_split,
  })

  rex.action({
    name = "rexeditor_open",
    title = "rexeditor: Open Diff",
    run = function(ctx)
      if config.default_mode == "float" then
        open_or_toggle_float(ctx)
      else
        open_right_split(ctx)
      end
    end,
  })

  if config.keymap then
    rex.bind(config.keymap, "rexeditor_open")
  end
end

return M
