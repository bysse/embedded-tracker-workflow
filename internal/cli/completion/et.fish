# fish completion for et. Enable with: et completion fish | source
function __et_complete
    set -l tokens (commandline -opc) (commandline -ct)
    set -e tokens[1]
    set -l out (et __complete $tokens 2>/dev/null)
    if test "$out[1]" = ":file"
        __fish_complete_path (commandline -ct)
        return
    end
    printf '%s\n' $out
end
complete -c et -f -a '(__et_complete)'
