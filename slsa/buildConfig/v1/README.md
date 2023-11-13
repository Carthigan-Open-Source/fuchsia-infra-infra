# Fuchsia SLSA v1 spec

This document is a loose description of the SLSA v1 spec. The spec may well _grow_, but it will not shrink to less than this size.

## Statement (Proto)

| Field           | Description            | Default                           |
| --------------- | ---------------------- | --------------------------------- |
| `Type`          | Statement type/version | <https://in-toto.io/Statement/v1> |
| `Subject`       | See Resource Descriptor | See Resource Descriptor            |
| `PredicateType` | Predicate type/version | <https://slsa.dev/provenance/v1>  |
| `Predicate`     | See Predicate          | See Predicate                     |

## Resource Descriptor (Proto)

| Field    | Description           | Default |
| -------- | --------------------- | ------- |
| `Name`   | The CIPD package name |         |
| `Digest` | The CIPD instance ID  |         |

## Predicate (JSON)

| Field             | Description          | Default              |
| ----------------- | -------------------- | -------------------- |
| `buildDefinition` | See Build Definition | See Build Definition |
| `runDetails`      | See Run Details      | See Run Details      |

## Build definition (JSON)

| Field                                             | Description                                | Default                                                                            |
| ------------------------------------------------- | ------------------------------------------ | ---------------------------------------------------------------------------------- |
| `buildType`                                       | Link to this document                      | <https://fuchsia.googlesource.com/infra/infra/+/refs/heads/main/slsa/buildConfig/v1> |
| `externalParameters.buildConfigSource.repository` | Location of recipes repository             | `git+https://fuchsia.googlesource.com/infra/recipes`                               |
| `externalParameters.buildConfigSource.path`       | Recipes entry point                        | `recipes.py`                                                                       |

## Run details (JSON)

| Field     | Description                                   | Default                                           |
| --------- | --------------------------------------------- | ------------------------------------------------- |
| `builder` | Chosen ID registered with BCID (currently L1) | `//bcid.corp.google.com/builders/luci/fuchsia/l1` |
