# NOVA: tells the terminal where a command begins and ends, and nothing else.
if status is-interactive; and not set -q __nova_w
    set -g __nova_w @WORD@
    function __nova_say
        printf '\e]7733;%s;%s\a' $__nova_w "$argv[1]"
    end
    function __nova_clean
        string sub -l 4000 -- "$argv[1]" | string replace -a '\\' '\\\\' | string replace -a ';' '\\x3b' | string replace -ar '[[:cntrl:]]' '?' | string join '\\x0a'
    end
    function __nova_run --on-event fish_preexec
        set -l w +
        test -n "$fish_private_mode"; and set w -
        __nova_say "C;$w;"(__nova_clean "$argv[1]")
    end
    function __nova_end --on-event fish_postexec
        __nova_say "D;$status"
    end
    function __nova_before --on-event fish_prompt
        __nova_say "P;"(__nova_clean "$PWD")
    end
end
