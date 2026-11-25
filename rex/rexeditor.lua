-- Neovim-style Rex plugin module for rexeditor.
-- Installed to ~/.config/rex/plugins/rexeditor.lua via `make install`.
--
-- Usage in ~/.config/rex/init.lua:
--   require("plugins.rexeditor").setup({
--     default_mode = "float", -- "float" | "split"
--     tree_side = "left",     -- "left" | "right"
--     float_width = 0.90,
--     float_height = 0.90,
--     split_width = 0.58,
--     keymaps = {
--       open = "cmd+shift+f",
--       split = "cmd+alt+f",
--     },
--   })

local M = {}

local shell = "com.superlogical.terminal.shell"

local defaults = {
  bin = "rexeditor",
  default_mode = "float", -- "float" | "split"
  tree_side = "left",     -- "left" | "right"
  float_width = 0.90,
  float_height = 0.90,
  split_width = 0.58,
  keymaps = {
    open = "cmd+shift+f",
    split = "cmd+alt+f",
  },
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

function M.setup(user_opts)
  local config = merge_tables(defaults, user_opts)

  -- Track each terminal block's latest working directory so rexeditor opens
  -- directly in the focused pane's Git repository.
  local block_cwds = {}
  if rex.on then
    pcall(function()
      rex.on("terminal.pwd_changed", function(ev)
        if ev and ev.block_id and ev.pwd and ev.pwd ~= "" then
          block_cwds[ev.block_id] = ev.pwd
        end
      end)
    end)
  end

  local function rexeditor_block(ctx)
    local opts = {
      command = { config.bin, "ui", "--tree", config.tree_side },
    }
    if ctx and ctx.block_id and block_cwds[ctx.block_id] then
      opts.cwd = block_cwds[ctx.block_id]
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

  rex.action({
    name = "rexeditor.float",
    title = "rexeditor: Open Floating Diff Pane",
    run = open_float,
  })

  rex.action({
    name = "rexeditor.split",
    title = "rexeditor: Open Right Split Diff Pane",
    run = open_right_split,
  })

  rex.action({
    name = "rexeditor.open",
    title = "rexeditor: Open Diff (Default Mode)",
    run = function(ctx)
      if config.default_mode == "split" then
        open_right_split(ctx)
      else
        open_float(ctx)
      end
    end,
  })

  if config.keymaps then
    if config.keymaps.open then
      rex.bind(config.keymaps.open, "rexeditor.open")
    end
    if config.keymaps.split then
      rex.bind(config.keymaps.split, "rexeditor.split")
    end
  end
end

return M
