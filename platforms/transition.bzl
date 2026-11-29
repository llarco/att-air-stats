"""Platform transition rule so OCI images cross-compile to linux/amd64 while oci_push runs natively on the host."""

def _linux_amd64_transition_impl(_settings, _attr):
    return {
        "//command_line_option:platforms": "//platforms:linux_amd64",
    }

_linux_amd64_transition = transition(
    implementation = _linux_amd64_transition_impl,
    inputs = [],
    outputs = ["//command_line_option:platforms"],
)

def _linux_amd64_filegroup_impl(ctx):
    target = ctx.attr.src[0]
    return [
        DefaultInfo(files = target[DefaultInfo].files),
    ]

linux_amd64_filegroup = rule(
    implementation = _linux_amd64_filegroup_impl,
    attrs = {
        "src": attr.label(
            cfg = _linux_amd64_transition,
            mandatory = True,
        ),
        "_allowlist_function_transition": attr.label(
            default = "@bazel_tools//tools/allowlists/function_transition_allowlist",
        ),
    },
)
