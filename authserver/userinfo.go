package authserver

import (
	"time"

	"github.com/zitadel/oidc/v3/pkg/oidc"
	"golang.org/x/text/language"
)

// UserInfo receives the standard claims a UserRepo reports for a subject.
// Claims that are never set are left out of the userinfo response and the ID token.
type UserInfo interface {
	SetSubject(sub string)
	SetName(name string)
	SetGivenName(name string)
	SetFamilyName(name string)
	SetMiddleName(name string)
	SetNickname(name string)
	SetPreferredUsername(name string)
	SetProfile(profile string)
	SetPicture(picture string)
	SetWebsite(website string)
	SetGender(gender string)
	SetBirthdate(birthdate string)
	SetZoneinfo(zoneinfo string)
	SetLocale(locale language.Tag)
	SetUpdatedAt(t time.Time)
	SetEmail(email string, verified bool)
	SetPhone(phone string, verified bool)
	AppendClaims(key string, value any)
}

type userInfo struct {
	u *oidc.UserInfo
}

var _ UserInfo = userInfo{}

func (i userInfo) SetSubject(sub string)            { i.u.Subject = sub }
func (i userInfo) SetName(name string)              { i.u.Name = name }
func (i userInfo) SetGivenName(name string)         { i.u.GivenName = name }
func (i userInfo) SetFamilyName(name string)        { i.u.FamilyName = name }
func (i userInfo) SetMiddleName(name string)        { i.u.MiddleName = name }
func (i userInfo) SetNickname(name string)          { i.u.Nickname = name }
func (i userInfo) SetPreferredUsername(name string) { i.u.PreferredUsername = name }
func (i userInfo) SetProfile(profile string)        { i.u.Profile = profile }
func (i userInfo) SetPicture(picture string)        { i.u.Picture = picture }
func (i userInfo) SetWebsite(website string)        { i.u.Website = website }
func (i userInfo) SetGender(gender string)          { i.u.Gender = oidc.Gender(gender) }
func (i userInfo) SetBirthdate(birthdate string)    { i.u.Birthdate = birthdate }
func (i userInfo) SetZoneinfo(zoneinfo string)      { i.u.Zoneinfo = zoneinfo }
func (i userInfo) SetUpdatedAt(t time.Time)         { i.u.UpdatedAt = oidc.FromTime(t) }

// SetLocale leaves the locale claim out for an undetermined tag rather than sending null.
func (i userInfo) SetLocale(locale language.Tag) {
	if locale.IsRoot() {
		i.u.Locale = nil
		return
	}
	i.u.Locale = oidc.NewLocale(locale)
}
func (i userInfo) AppendClaims(key string, value any) {
	i.u.AppendClaims(key, value)
}

func (i userInfo) SetEmail(email string, verified bool) {
	i.u.Email = email
	i.u.EmailVerified = oidc.Bool(verified)
}

func (i userInfo) SetPhone(phone string, verified bool) {
	i.u.PhoneNumber = phone
	i.u.PhoneNumberVerified = oidc.Bool(verified)
}
