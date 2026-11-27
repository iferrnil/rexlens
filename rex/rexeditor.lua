-- Neovim-style Rex plugin module for rexeditor.
-- Installed to ~/.config/rex/plugins/rexeditor.lua via `make install`.
--
-- Usage in ~/.config/rex/init.lua:
--   require("plugins.rexeditor").setup({
--     default_mode = "float",   -- "float" (centered floating layer) | "split" (right pane)
--     tree_side = "right",      -- "right" | "left" (can also flip live inside TUI with Shift+B)
--     tree_mode = "all",        -- "all" (full repo tree; toggle live with 'a') | "changed" (changed files only)
--     icons = nil,              -- "unicode" | "nerd" | "none" (nil = use config.json / $REXEDITOR_ICONS / "unicode")
--     diff_theme = "github",    -- "github" | "catppuccin" | "tokyo" | "nord" | "minimal"
--     -- live_watch = true,     -- real-time ~200ms pane updates even while unfocused (default true)
--     -- watch_debounce_ms = 200,
--     colors = {                -- optional hex overrides (or "none" for transparent line bg)
--       -- add_line = "#12261e", add_word = "#1f5c41", add_gutter = "#18372a", add_sign = "#3fb950",
--       -- del_line = "#2c161b", del_word = "#6e2736", del_gutter = "#3f1d25", del_sign = "#f85149",
--       -- visual_bg = "#263554",
--     },
--     float_width = 0.90,
--     float_height = 0.90,
--     split_width = 0.58,
--     keymap = "cmd+shift+f",     -- set to false to disable default binding
--     -- dock_keymap = "cmd+shift+d", -- optional binding to pin/unpin float <-> right split without restarting
--     -- keybindings = {        -- optional per-action TUI key overrides (set false/{} to disable)
--     --   repoSearch = { "ctrl+f", "ctrl+g" },
--     --   revertHunk = false,
--     --   revertFile = false,
--     -- },
--   })

local M = {}

local shell = "com.superlogical.terminal.shell"
local label_prefix = "rexeditor · "

local defaults = {
  bin = "rexeditor",
  default_mode = "float", -- "float" | "split"
  tree_side = "right",    -- "right" | "left"
  tree_mode = "all",      -- "all" | "changed"
  icons = nil,            -- nil = use config.json / $REXEDITOR_ICONS / "unicode" ("unicode" | "nerd" | "none")
  diff_theme = nil,       -- nil = use config.json / $REXEDITOR_DIFF_THEME / default ("github")
  live_watch = nil,       -- nil = use config.json / default (true); set false to disable live watching
  watch_debounce_ms = nil,-- nil = use config.json / default (200)
  colors = {},            -- optional overrides: add_line, add_word, add_gutter, add_sign, del_line, del_word, del_gutter, del_sign
  auto_bounds = true,     -- adapt float size to Rex window dimensions (88% / 95% / 100%)
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,
  keymap = "cmd+shift+f",
  dock_keymap = nil,      -- optional keybinding (e.g. "cmd+shift+d") for float <-> right split toggle
  keybindings = {},       -- optional TUI action overrides forwarded via --keybindings JSON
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

local function exec_run(argv)
  if type(rex.exec) == "table" and type(rex.exec.run) == "function" then
    local ok, res = pcall(rex.exec.run, argv)
    if ok then
      return res
    end
    return nil
  elseif type(rex.exec) == "function" then
    local ok, res = pcall(rex.exec, argv)
    if ok then
      return res
    end
    return nil
  end
  return nil
end

local cached_local_host = false

local function get_local_host()
  if cached_local_host ~= false then
    return cached_local_host
  end
  local host = os.getenv("HOSTNAME") or os.getenv("HOST")
  if type(host) ~= "string" or host == "" then
    local res = exec_run({ "hostname" })
    if type(res) == "table" and type(res.stdout) == "string" then
      host = res.stdout:match("^%s*(.-)%s*$")
    end
  end
  if type(host) == "string" and host ~= "" then
    cached_local_host = host:lower()
  else
    cached_local_host = nil
  end
  return cached_local_host
end

local function is_local_file_authority(authority)
  local auth = authority:lower()
  if auth == "" or auth == "localhost" then
    return true
  end
  local host = get_local_host()
  if not host then
    return false
  end
  local short_auth = auth:gsub("%.local$", "")
  local short_host = host:gsub("%.local$", "")
  return auth == host or short_auth == short_host
end

local function parse_file_url(url)
  if type(url) ~= "string" then
    return nil
  end
  local authority, path = url:match("^file://([^/]*)(/.*)$")
  if not authority or not path then
    return nil
  end
  if not is_local_file_authority(authority) then
    return nil
  end
  path = path:gsub("[?#].*$", "")
  local has_bad_char = false
  path = path:gsub("%%(%x%x)", function(hex)
    local b = tonumber(hex, 16)
    if b == 0 or b < 0x20 or b == 0x7f then
      has_bad_char = true
      return ""
    end
    return string.char(b)
  end)
  if has_bad_char or path:find("[%z\1-\31\127]") then
    return nil
  end
  return path
end

local function json_escape(s)
  local escaped = tostring(s):gsub('[\\"\0-\31]', function(ch)
    local b = string.byte(ch)
    if ch == "\\" then return "\\\\" end
    if ch == '"' then return '\\"' end
    if ch == "\b" then return "\\b" end
    if ch == "\f" then return "\\f" end
    if ch == "\n" then return "\\n" end
    if ch == "\r" then return "\\r" end
    if ch == "\t" then return "\\t" end
    return string.format("\\u%04x", b)
  end)
  return '"' .. escaped .. '"'
end

-- Resolve the Git repository root and git dir for cwd in a single git call.
local function resolve_git_paths(cwd)
  if type(cwd) ~= "string" or cwd == "" then
    return cwd, nil
  end
  local res = exec_run({ "git", "-C", cwd, "rev-parse", "--show-toplevel", "--absolute-git-dir" })
  if type(res) == "table" and type(res.stdout) == "string" then
    local lines = {}
    for line in res.stdout:gmatch("([^\r\n]+)") do
      table.insert(lines, line)
    end
    if lines[1] and lines[1] ~= "" then
      return lines[1], lines[2]
    end
  end
  return cwd, nil
end

local function resolve_focused_cwd(ctx)
  if not ctx or not ctx.session_id or not ctx.block_id then
    return nil, nil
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
    return resolve_git_paths(cwd)
  end
  return nil, nil
end

local function is_rexeditor_label(label)
  return type(label) == "string" and (label == "rexeditor" or label:sub(1, #label_prefix) == label_prefix)
end

local function matches_repo_label(label, target_label)
  if type(label) ~= "string" or type(target_label) ~= "string" or target_label == "" then
    return false
  end
  if label == target_label then
    return true
  end
  local suffix_prefix = target_label .. " ("
  return label:sub(1, #suffix_prefix) == suffix_prefix
end

local function get_active_window(ctx)
  if type(ctx) ~= "table" or type(ctx.session_id) ~= "string" or ctx.session_id == "" then
    return nil
  end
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
local function estimate_window_size(ctx, active_win)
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
  active_win = active_win or get_active_window(ctx)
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

local function clamp_fraction(v, fallback)
  if type(v) ~= "number" or v ~= v then
    return fallback
  end
  return math.max(0.20, math.min(1.0, v))
end

-- Adaptive 3-tier floating bounds:
--   Large  (>=160 cols & >=42 rows): config.float_width x config.float_height (default 88%)
--   Medium (>=110 cols & >=28 rows): 95% x 95%
--   Small  (<110 cols or <28 rows) : 100% x 100% full-bleed inside Rex
local function adaptive_float_bounds(ctx, config, active_win)
  local fw = clamp_fraction(config.float_width, 0.88)
  local fh = clamp_fraction(config.float_height, 0.88)
  if not config.auto_bounds then
    return centered_bounds(fw, fh)
  end

  local cols, rows = estimate_window_size(ctx, active_win)
  if not cols or not rows then
    return centered_bounds(fw, fh)
  end

  if cols < 110 or rows < 28 then
    return { 0.0, 0.0, 1.0, 1.0 }
  end
  if cols < 160 or rows < 42 then
    return centered_bounds(0.95, 0.95)
  end
  return centered_bounds(fw, fh)
end

local function is_rexeditor_block_in_win(active_win, block_id)
  if not active_win or type(active_win.layers) ~= "table" or type(block_id) ~= "string" or block_id == "" then
    return false
  end
  for _, layer in ipairs(active_win.layers) do
    if type(layer.blocks) == "table" then
      for _, blk in ipairs(layer.blocks) do
        if blk.block_id == block_id and is_rexeditor_label(blk.label) then
          return true
        end
      end
    end
  end
  return false
end

-- Locate an existing rexeditor block in the active window (either floating or tiled).
local function find_rexeditor_block_anywhere(ctx, target_label, active_win)
  active_win = active_win or get_active_window(ctx)
  if not active_win or type(active_win.layers) ~= "table" then
    return nil, false, nil
  end

  local matched_id, matched_float, matched_layer = nil, false, nil
  for _, layer in ipairs(active_win.layers) do
    if type(layer.blocks) == "table" then
      local layer_float = layer.kind ~= "tiled"
      for _, blk in ipairs(layer.blocks) do
        if is_rexeditor_label(blk.label) then
          if blk.block_id == ctx.block_id or blk.block_id == active_win.focused_block_id then
            return blk.block_id, layer_float, layer
          end
          if not matched_id and matches_repo_label(blk.label, target_label) then
            matched_id, matched_float, matched_layer = blk.block_id, layer_float, layer
          end
        end
      end
    end
  end
  return matched_id, matched_float, matched_layer
end

-- Pick a non-rexeditor tiled block in active_win to dock next to when moving float -> split.
local function find_dock_anchor_block(active_win, exclude_block_id)
  if not active_win or type(active_win.layers) ~= "table" then
    return nil
  end

  local win_focused = active_win.focused_block_id
  if type(win_focused) == "string" and win_focused ~= "" and
     win_focused ~= exclude_block_id and not is_rexeditor_block_in_win(active_win, win_focused) then
    for _, layer in ipairs(active_win.layers) do
      if layer.kind == "tiled" and type(layer.blocks) == "table" then
        for _, blk in ipairs(layer.blocks) do
          if blk.block_id == win_focused then
            return win_focused
          end
        end
      end
    end
  end

  for _, layer in ipairs(active_win.layers) do
    if layer.kind == "tiled" then
      if type(layer.focused_block_id) == "string" and layer.focused_block_id ~= "" and
         layer.focused_block_id ~= exclude_block_id and not is_rexeditor_block_in_win(active_win, layer.focused_block_id) then
        return layer.focused_block_id
      end
      if type(layer.blocks) == "table" then
        for _, blk in ipairs(layer.blocks) do
          if blk.block_id and blk.block_id ~= exclude_block_id and not is_rexeditor_label(blk.label) then
            return blk.block_id
          end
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

  local function encode_keybindings_json(tbl)
    if type(tbl) ~= "table" then
      return nil
    end
    local keys = {}
    for k in pairs(tbl) do
      if type(k) == "string" and k ~= "" then
        table.insert(keys, k)
      end
    end
    table.sort(keys)
    local parts = {}
    for _, k in ipairs(keys) do
      local v = tbl[k]
      if v == false then
        table.insert(parts, json_escape(k) .. ":false")
      elseif type(v) == "string" then
        table.insert(parts, json_escape(k) .. ":" .. json_escape(v))
      elseif type(v) == "table" then
        local arr = {}
        for _, item in ipairs(v) do
          if type(item) == "string" then
            table.insert(arr, json_escape(item))
          end
        end
        table.insert(parts, json_escape(k) .. ":[" .. table.concat(arr, ",") .. "]")
      end
    end
    if #parts == 0 then
      return nil
    end
    return "{" .. table.concat(parts, ",") .. "}"
  end

  local function rexeditor_block(cwd, ctx, active_win)
    local cmd = { config.bin, "ui", "--tree", config.tree_side, "--tree-mode", config.tree_mode }
    local opts = { command = cmd }

    if cwd and cwd ~= "" then
      opts.cwd = cwd
      table.insert(cmd, "--repo")
      table.insert(cmd, cwd)
    end
    if type(ctx) == "table" and type(ctx.session_id) == "string" and ctx.session_id ~= "" and
       type(ctx.block_id) == "string" and ctx.block_id ~= "" and
       not is_rexeditor_block_in_win(active_win, ctx.block_id) then
      table.insert(cmd, "--source-session")
      table.insert(cmd, ctx.session_id)
      table.insert(cmd, "--source-block")
      table.insert(cmd, ctx.block_id)
    end

    if type(config.icons) == "string" and config.icons ~= "" then
      table.insert(cmd, "--icons")
      table.insert(cmd, config.icons)
    end
    if type(config.diff_theme) == "string" and config.diff_theme ~= "" then
      table.insert(cmd, "--diff-theme")
      table.insert(cmd, config.diff_theme)
    end
    if type(config.live_watch) == "boolean" then
      table.insert(cmd, "--live-watch=" .. tostring(config.live_watch))
    end
    if type(config.watch_debounce_ms) == "number" and config.watch_debounce_ms > 0 then
      table.insert(cmd, "--watch-debounce")
      table.insert(cmd, tostring(math.floor(config.watch_debounce_ms)))
    end
    if type(config.colors) == "table" then
      local color_flags = {
        add_line = "--add-line-bg",
        add_word = "--add-word-bg",
        add_gutter = "--add-gutter-bg",
        add_sign = "--add-sign-fg",
        del_line = "--del-line-bg",
        del_word = "--del-word-bg",
        del_gutter = "--del-gutter-bg",
        del_sign = "--del-sign-fg",
        visual_bg = "--visual-bg",
      }
      for key, flag in pairs(color_flags) do
        local val = config.colors[key]
        if type(val) == "string" and val ~= "" then
          table.insert(cmd, flag)
          table.insert(cmd, val)
        end
      end
    end
    local keybindings_json = encode_keybindings_json(config.keybindings)
    if keybindings_json then
      table.insert(cmd, "--keybindings")
      table.insert(cmd, keybindings_json)
    end

    return rex.layout.block({
      flavor = shell,
      label = make_label(cwd),
      options = opts,
    })
  end

  local function record_source_pane(cwd, git_dir, ctx, active_win)
    if not cwd or cwd == "" or type(ctx) ~= "table" or type(ctx.session_id) ~= "string" or ctx.session_id == "" or type(ctx.block_id) ~= "string" or ctx.block_id == "" then
      return
    end
    if is_rexeditor_block_in_win(active_win, ctx.block_id) then
      return
    end
    if not git_dir or git_dir == "" then
      local _, resolved_git = resolve_git_paths(cwd)
      git_dir = resolved_git
    end
    if not git_dir or git_dir == "" then
      return
    end

    local state_dir = git_dir .. "/rexeditor"
    exec_run({ "mkdir", "-p", "--", state_dir })

    local target = state_dir .. "/source-pane.json"
    local tmp = string.format("%s/.source-pane.%d-%d.tmp", state_dir, os.time(), math.random(100000, 999999))
    local f = io.open(tmp, "w")
    if not f then
      return
    end
    local payload = string.format('{"session_id":%s,"block_id":%s}\n', json_escape(ctx.session_id), json_escape(ctx.block_id))
    local ok_w = f:write(payload)
    local ok_c = f:close()
    if not ok_w or not ok_c then
      os.remove(tmp)
      return
    end
    local ok_r = os.rename(tmp, target)
    if not ok_r then
      os.remove(tmp)
    end
  end

  local function open_or_toggle_float(ctx)
    if type(ctx) ~= "table" or type(ctx.session_id) ~= "string" or ctx.session_id == "" then
      return
    end
    local cwd, git_dir = resolve_focused_cwd(ctx)
    local target_label = make_label(cwd)
    local active_win = get_active_window(ctx)
    local blk_id, is_floating, layer = find_rexeditor_block_anywhere(ctx, target_label, active_win)

    if blk_id then
      local is_focused = (blk_id == ctx.block_id) or (active_win and blk_id == active_win.focused_block_id)
      if is_floating and layer and layer.layer_id then
        if is_focused and layer.state ~= "minimized" then
          pcall(rex.session.set_layer_state, {
            session_id = ctx.session_id,
            layer_id = layer.layer_id,
            state = "minimized",
          })
          return
        end

        record_source_pane(cwd, git_dir, ctx, active_win)
        local ok_set = pcall(rex.session.set_layer_state, {
          session_id = ctx.session_id,
          layer_id = layer.layer_id,
          state = "normal",
          focus = true,
        })
        if ok_set then
          return
        end
      else
        if is_focused then
          pcall(rex.session.float_block, {
            session_id = ctx.session_id,
            block_id = blk_id,
            bounds = adaptive_float_bounds(ctx, config, active_win),
          })
          pcall(rex.session.focus_block, {
            session_id = ctx.session_id,
            block_id = blk_id,
          })
          return
        end
        record_source_pane(cwd, git_dir, ctx, active_win)
        local ok_focus = pcall(rex.session.focus_block, {
          session_id = ctx.session_id,
          block_id = blk_id,
        })
        if ok_focus then
          return
        end
      end
    end

    record_source_pane(cwd, git_dir, ctx, active_win)
    pcall(rex.session.new_layer, {
      session_id = ctx.session_id,
      bounds = adaptive_float_bounds(ctx, config, active_win),
      focus = true,
      layout = rexeditor_block(cwd, ctx, active_win),
    })
  end

  local function open_right_split(ctx)
    if type(ctx) ~= "table" or type(ctx.session_id) ~= "string" or ctx.session_id == "" then
      return
    end
    local cwd, git_dir = resolve_focused_cwd(ctx)
    local target_label = make_label(cwd)
    local active_win = get_active_window(ctx)
    local blk_id, is_floating, layer = find_rexeditor_block_anywhere(ctx, target_label, active_win)

    if blk_id then
      local is_focused = (blk_id == ctx.block_id) or (active_win and blk_id == active_win.focused_block_id)
      if is_floating then
        if layer and layer.state == "minimized" then
          record_source_pane(cwd, git_dir, ctx, active_win)
          local anchor_id = find_dock_anchor_block(active_win, blk_id)
          if anchor_id then
            local sw = clamp_fraction(config.split_width, 0.58)
            local before_ratio = math.max(0.20, math.min(0.80, 1.0 - sw))
            local ok_mv = pcall(rex.session.move_block, {
              session_id = ctx.session_id,
              block_id = blk_id,
              anchor_block_id = anchor_id,
              direction = "horizontal",
              side = "after",
              ratio = before_ratio,
            })
            if ok_mv then
              pcall(rex.session.focus_block, {
                session_id = ctx.session_id,
                block_id = blk_id,
              })
              return
            end
          end
          if layer.layer_id then
            local ok_set = pcall(rex.session.set_layer_state, {
              session_id = ctx.session_id,
              layer_id = layer.layer_id,
              state = "normal",
              focus = true,
            })
            if ok_set then
              return
            end
          end
        else
          if is_focused and layer and layer.layer_id then
            pcall(rex.session.set_layer_state, {
              session_id = ctx.session_id,
              layer_id = layer.layer_id,
              state = "minimized",
            })
            return
          end
          record_source_pane(cwd, git_dir, ctx, active_win)
          if layer and layer.layer_id then
            local ok_set = pcall(rex.session.set_layer_state, {
              session_id = ctx.session_id,
              layer_id = layer.layer_id,
              state = "normal",
              focus = true,
            })
            if ok_set then
              return
            end
          end
        end
      else
        if is_focused then
          local ok_f, res_f = pcall(rex.session.float_block, {
            session_id = ctx.session_id,
            block_id = blk_id,
            bounds = adaptive_float_bounds(ctx, config, active_win),
          })
          if ok_f and type(res_f) == "table" and res_f.layer_id then
            pcall(rex.session.set_layer_state, {
              session_id = ctx.session_id,
              layer_id = res_f.layer_id,
              state = "minimized",
            })
            return
          end
        end
        record_source_pane(cwd, git_dir, ctx, active_win)
        local ok_focus = pcall(rex.session.focus_block, {
          session_id = ctx.session_id,
          block_id = blk_id,
        })
        if ok_focus then
          return
        end
      end
    end

    record_source_pane(cwd, git_dir, ctx, active_win)
    local anchor_id = ctx.block_id
    if type(anchor_id) ~= "string" or anchor_id == "" then
      anchor_id = find_dock_anchor_block(active_win, nil)
    end
    if type(anchor_id) ~= "string" or anchor_id == "" then
      return
    end
    local sw = clamp_fraction(config.split_width, 0.58)
    local before_ratio = math.max(0.20, math.min(0.80, 1.0 - sw))
    pcall(rex.session.new_split, {
      session_id = ctx.session_id,
      anchor_id = anchor_id,
      direction = "horizontal",
      side = "after",
      ratio = before_ratio,
      focus = true,
      layout = rexeditor_block(cwd, ctx, active_win),
    })
  end

  -- Toggle seamlessly between floating layer and right split without restarting the rexeditor process.
  local function toggle_float_split(ctx)
    if type(ctx) ~= "table" or type(ctx.session_id) ~= "string" or ctx.session_id == "" then
      return
    end
    local cwd, git_dir = resolve_focused_cwd(ctx)
    local target_label = make_label(cwd)
    local active_win = get_active_window(ctx)
    local blk_id, is_floating, layer = find_rexeditor_block_anywhere(ctx, target_label, active_win)

    if not blk_id then
      if config.default_mode == "float" then
        open_or_toggle_float(ctx)
      else
        open_right_split(ctx)
      end
      return
    end

    record_source_pane(cwd, git_dir, ctx, active_win)

    if is_floating then
      local anchor_id = find_dock_anchor_block(active_win, blk_id)
      if anchor_id then
        local sw = clamp_fraction(config.split_width, 0.58)
        local before_ratio = math.max(0.20, math.min(0.80, 1.0 - sw))
        pcall(rex.session.move_block, {
          session_id = ctx.session_id,
          block_id = blk_id,
          anchor_block_id = anchor_id,
          direction = "horizontal",
          side = "after",
          ratio = before_ratio,
        })
        pcall(rex.session.focus_block, {
          session_id = ctx.session_id,
          block_id = blk_id,
        })
      elseif layer and layer.layer_id and layer.state == "minimized" then
        pcall(rex.session.set_layer_state, {
          session_id = ctx.session_id,
          layer_id = layer.layer_id,
          state = "normal",
          focus = true,
        })
      end
      return
    end

    local bounds = adaptive_float_bounds(ctx, config, active_win)
    pcall(rex.session.float_block, {
      session_id = ctx.session_id,
      block_id = blk_id,
      bounds = bounds,
    })
    pcall(rex.session.focus_block, {
      session_id = ctx.session_id,
      block_id = blk_id,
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
    name = "rexeditor_toggle_dock",
    title = "rexeditor: Toggle Float / Right Split",
    run = toggle_float_split,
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
  if config.dock_keymap then
    rex.bind(config.dock_keymap, "rexeditor_toggle_dock")
  end
end

return M
