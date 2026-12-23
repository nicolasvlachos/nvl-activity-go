// Package activity records who did what to which record, and reads it back.
//
// Declare the events and their fields in [Config].Events, then create a
// [Service] with [New]. It needs a [Repository] and an [Authorizer]. Nothing is
// permitted by default, and fields that are not declared are refused.
//
// Record entries with [Service.Record], which is safe to retry. Read them with
// [Service.Timeline], [Service.List] and [Service.Find]. Run [Service.Purge]
// regularly to delete entries whose retention has ended, and [Service.Doctor]
// to check the installation.
//
// The core uses only the standard library. Related packages:
//
//   - database/postgres stores entries, database/memory is for tests
//   - present turns entries into sentences and into JSON for a frontend
//   - adapters/laravel records model changes in Laravel Go automatically
package activity
