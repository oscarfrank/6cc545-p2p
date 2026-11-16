# CW2 supplied scaffold and source acknowledgement

This support code is supplied teaching infrastructure and incomplete student wireframes.
Mark supplied files and your own changes in the implementation log. Students must be
able to explain their final implementation and follow the assessment AI-use guidance.
No completed assessed event bus, storage, TLS/JWT validator, membership, transfer or
synchronisation algorithm is provided. TODO methods deliberately fail or deny access.

Standard-library packages use the installed Go distribution. Week9 adds
`github.com/golang-jwt/jwt/v5` pinned to v5.3.1; download through Go modules, preserve
go.sum and acknowledge the dependency and its MIT licence. The package source is not
vendored here. Existing gRPC/Protobuf dependencies and generated files remain part of
your CW1 repository; preserve their source/licence notices. No credential or real
student data is included in these wireframes. Test keys are fixed test fixtures only.

Official technical references are listed in the workbooks and DEPENDENCIES_CW2.md.
