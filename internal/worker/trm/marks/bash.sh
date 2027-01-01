# NOVA: tells the terminal where a command begins and ends, and nothing else.
# It is read once, before the first prompt, after all start files.
if [[ $- == *i* && -z ${__nova_w-} ]] && (( BASH_VERSINFO[0] * 100 + BASH_VERSINFO[1] >= 404 )); then
  __nova_w=@WORD@
  __nova_e='\[\e]7733;@WORD@;B\a\]'
  __nova_h=
  __nova_say() { builtin printf '\e]7733;%s;%s\a' "$__nova_w" "$1"; }
  __nova_clean() {
    local LC_ALL=C.UTF-8 s=${1:0:4000}
    s=${s//\\/\\\\}; s=${s//;/\\x3b}; s=${s//$'\n'/\\x0a}; s=${s//$'\t'/\\x09}
    __nova_r=${s//[[:cntrl:]]/?}
  }
  __nova_last() { local HISTTIMEFORMAT=; __nova_h=$(builtin history 1 2>/dev/null); }
  __nova_run() {
    local o=$__nova_h w=+
    __nova_last
    [[ $__nova_h == "$o" ]] && w='='
    [[ -o history && -n ${HISTFILE-} ]] || w=-
    [[ $__nova_h =~ ^\ *[0-9]+[*\ ]\ (.*)$ ]] && __nova_clean "${BASH_REMATCH[1]}" || { w=-; __nova_r=; }
    [[ $w == - ]] && __nova_r=
    __nova_say "C;$w;$__nova_r"
  }
  __nova_before() {
    local c=$?
    __nova_say "D;$c"
    __nova_clean "$PWD"; __nova_say "P;$__nova_r"
    __nova_last
    return $c
  }
  __nova_after() {
    local c=$?
    [[ ${PS1-} == *"$__nova_e" ]] || PS1=${PS1-}$__nova_e
    [[ ${PS0-} == *'$(__nova_run)' ]] || PS0=${PS0-}'$(__nova_run)'
    return $c
  }
  export -n PROMPT_COMMAND
  if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
    for __nova_i in "${!PROMPT_COMMAND[@]}"; do
      [[ -n ${NOVA_MARKS-} ]] && PROMPT_COMMAND[__nova_i]=${PROMPT_COMMAND[__nova_i]//"$NOVA_MARKS"/:}
    done
    PROMPT_COMMAND=(__nova_before "${PROMPT_COMMAND[@]}" __nova_after)
  else
    [[ -n ${NOVA_MARKS-} ]] && PROMPT_COMMAND=${PROMPT_COMMAND//"$NOVA_MARKS"/:}
    PROMPT_COMMAND="__nova_before"$'\n'"${PROMPT_COMMAND:-:}"$'\n'"__nova_after"
  fi
  unset NOVA_MARKS __nova_i
  __nova_before
  __nova_after
fi
