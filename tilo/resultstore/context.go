// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package resultstore

import (
	"fmt"
)

// Context stores information necessary to create an Invocation. It is used to support
// tilo clients that use a distributed execution model, where multiple processes
// participate in creating, modifying, and finishing an Invocation.  This can be
// accomplished by serializing the Context as a JSON object and passing it to another
// process.
//
// When creating ResultStore entities, the name of the entity's parent must be provided
// for ResultStore to make the parent-child association.  The entity name is created by
// the ResultStore backend and returned from the UploadApi methods.  This cache is used to
// store those names as they are returned.
//
// All requests to modify an Invocation require an authorization token, which is specified
// when the Invocation is created. This cache also stores that token.
//
// Context getters return false if values are not present, or empty.  Setters return false
// when values are already set.  Attempting to ovewrite a value should always be
// considered a bug. For example: if the auth token is ovewritten, we can no longer upload
// to an invocation.  If an entity name is ovewritten, we can no longer associate children
// with that entity.
//
// Please do not add information to this interface unless it is necessary to support
// creating Invocations in a distributed manner.
type Context interface {
	// SetAuthToken stores the Invocation's auth token.
	SetAuthToken(string) bool
	// Returns the Invocation's auth token.
	AuthToken() (string, bool)

	// Stores the name of the Invocation.
	SetInvocation(name string) bool
	// Returns the name of the Invocation.
	Invocation() (string, bool)

	// Stores a Target's name under its ID.
	// associated with a different name.
	SetTarget(id, name string) bool
	// Returns a Target's name, given its ID.
	Target(id string) (string, bool)

	// Stores a ConfiguredTarget's name under its ID.
	SetConfiguredTarget(targetID, configID string, name string) bool
	// Returns a ConfiguredTarget's name, given its ID.
	ConfiguredTarget(targetID, configID string) (string, bool)
}

func NewContext() Context {
	return &rsContext{}
}

// The default Context implementation.
type rsContext struct {
	AuthTokenValue        string            `json:"auth_token"`
	InvocationName        string            `json:"invocation"`
	TargetNames           map[string]string `json:"targets"`
	ConfiguredTargetNames map[string]string `json:"configured_targets"`
}

func (c *rsContext) SetAuthToken(value string) bool {
	if c.AuthTokenValue != "" && c.AuthTokenValue != value {
		return false
	}
	c.AuthTokenValue = value
	return true
}

func (c *rsContext) AuthToken() (string, bool) {
	return c.AuthTokenValue, c.AuthTokenValue != ""
}

func (c *rsContext) SetInvocation(name string) bool {
	if c.InvocationName != "" && c.InvocationName != name {
		return false
	}
	c.InvocationName = name
	return true
}

func (c *rsContext) Invocation() (string, bool) {
	return c.InvocationName, c.InvocationName != ""
}

func (c *rsContext) SetTarget(id, name string) bool {
	c.ensureTargets()
	oldName, ok := c.Target(id)
	if ok && oldName != name {
		return false
	}
	c.TargetNames[id] = name
	return true
}

func (c *rsContext) Target(id string) (string, bool) {
	c.ensureTargets()
	val, ok := c.TargetNames[id]
	return val, ok
}

func (c *rsContext) SetConfiguredTarget(targetID, configID string, name string) bool {
	c.ensureConfiguredTargets()
	ID := c.createConfiguredTargetID(targetID, configID)
	oldName, ok := c.ConfiguredTarget(targetID, configID)
	if ok && oldName != name {
		return false
	}
	c.ConfiguredTargetNames[ID] = name
	return true
}

func (c *rsContext) ConfiguredTarget(targetID, configID string) (string, bool) {
	c.ensureConfiguredTargets()
	ID := c.createConfiguredTargetID(targetID, configID)
	val, ok := c.ConfiguredTargetNames[ID]
	return val, ok
}

func (c *rsContext) ensureTargets() {
	if c.TargetNames == nil {
		c.TargetNames = make(map[string]string)
	}
}
func (c *rsContext) ensureConfiguredTargets() {
	if c.ConfiguredTargetNames == nil {
		c.ConfiguredTargetNames = make(map[string]string)
	}
}

func (c rsContext) createConfiguredTargetID(targetID, configID string) string {
	return fmt.Sprintf("(target=%s,config=%s)", targetID, configID)
}
