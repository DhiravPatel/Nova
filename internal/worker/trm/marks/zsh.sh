# NOVA: tells the terminal where a command begins and ends, and nothing else.
# zsh reads this file instead of ~/.zshenv, which follows at once.
if [[ -n ${NOVA_ZDOTDIR+x} ]]; then export ZDOTDIR=$NOVA_ZDOTDIR; else unset ZDOTDIR; fi
unset NOVA_ZDOTDIR
if [[ -o interactive ]]; then
  typeset -g __nova_w=@WORD@
  __nova_say() { builtin printf '\e]7733;%s;%s\a' "$__nova_w" "$1" }
  __nova_clean() {
    emulate -L zsh
    local s=${1[1,4000]}
    s=${s//\\/\\\\}; s=${s//;/\\x3b}; s=${s//$'\n'/\\x0a}; s=${s//$'\t'/\\x09}
    typeset -g __nova_r=${s//[[:cntrl:]]/?}
  }
  __nova_run() {
    local w=+
    [[ -n $1 ]] || w=-
    __nova_clean "$1"
    __nova_say "C;$w;$__nova_r"
  }
  __nova_before() {
    local c=$?
    __nova_say "D;$c"
    __nova_clean "$PWD"; __nova_say "P;$__nova_r"
    return $c
  }
  __nova_after() {
    local c=$? e=$'%{\e]7733;@WORD@;B\a%}'
    [[ $PS1 == *"$e" ]] || PS1=$PS1$e
    (( $precmd_functions[(I)__nova_after] == $#precmd_functions )) || precmd_functions=(${precmd_functions:#__nova_after} __nova_after)
    return $c
  }
  typeset -ga precmd_functions preexec_functions
  precmd_functions=(__nova_before $precmd_functions __nova_after)
  preexec_functions=(__nova_run $preexec_functions)
fi
[[ -r ${ZDOTDIR:-$HOME}/.zshenv ]] && builtin source ${ZDOTDIR:-$HOME}/.zshenv
