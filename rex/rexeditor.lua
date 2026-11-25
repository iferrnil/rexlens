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

local defaults = {
  bin = "rexeditor",
  default_mode = "float", -- "float" | "split"
  tree_side = "right",    -- "right" | "left"
  tree_mode = "all",      -- "all" | "changed"
  float_width = 0.90,
  float_height = 0.90,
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

local function resolve_focused_cwd(ctx)
  if not ctx or not ctx.session_id or not ctx.block_id then
    return nil
  end

  local ok_proc, pres = pcall(rex.call, "com.superlogical.terminal.process", {
    session_id = ctx.session_id,
    block_id = ctx.block_id,
    args = {},
  })
  if ok_proc and type(pres) == "table" then
    if type(pres.foreground) == "table" and type(pres.foreground.cwd) == "string" and pres.foreground.cwd ~= "" then
      return pres.foreground.cwd
    end
    if type(pres.child) == "table" and type(pres.child.cwd) == "string" and pres.child.cwd ~= "" then
      return pres.child.cwd
    end
  end

  local ok_pwd, pwd_res = pcall(rex.call, "com.superlogical.terminal.pwd", {
    session_id = ctx.session_id,
    block_id = ctx.block_id,
    args = {},
  })
  if ok_pwd and type(pwd_res) == "table" and type(pwd_res.pwd) == "string" then
    return parse_file_url(pwd_res.pwd)
  end

  return nil
end

function M.setup(user_opts)
  local config = merge_tables(defaults, user_opts)

  local function rexeditor_block(ctx)
    local cmd = { config.bin, "ui", "--tree", config.tree_side, "--tree-mode", config.tree_mode }
    local opts = { command = cmd }

    local cwd = resolve_focused_cwd(ctx)
    if cwd and cwd ~= "" then
      opts.cwd = cwd
      table.insert(cmd, "--repo")
      table.insert(cmd, cwd)
    end

    return rex.layout.block({
      flavor = shell,
      label = "rexeditor",
      options = opts,
    })
  end

  local function open_float(ctx)
    rex.session.new_layer({
      session_id = ctx.session_id,
      bounds = centered_bounds(config.float_width, config.float_height),
      focus = true,
      layout = rexeditor_block(ctx),
    })
  end

  local function open_right_split(ctx)
    local before_ratio = math.max(0.20, math.min(0.80, 1.0 - config.split_width))
    rex.session.new_split({
      session_id = ctx.session_id,
      anchor_id = ctx.block_id,
      direction = "horizontal",
      side = "after",
      ratio = before_ratio,
      focus = true,
      layout = rexeditor_block(ctx),
    })
  end

  -- Rex requires custom action names in init.lua to have NO dots.
  rex.action({
    name = "rexeditor_float",
    title = "rexeditor: Open Floating Diff Pane",
    run = open_float,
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
        open_float(ctx)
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
