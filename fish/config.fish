if status is-interactive
    # Commands to run in interactive sessions can go here
end

# Auto-start Sway on tty1
#if test -z "$WAYLAND_DISPLAY" -a "$XDG_VTNR" = "1"
#    exec sway
#end
