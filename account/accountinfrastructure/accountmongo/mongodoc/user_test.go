package mongodoc

import (
	"testing"

	"github.com/reearth/reearthx/account/accountdomain"
	"github.com/reearth/reearthx/account/accountdomain/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"
)

func TestUserDocument_Model_Metadata(t *testing.T) {
	base := func() UserDocument {
		return UserDocument{
			ID:        accountdomain.NewUserID().String(),
			Name:      "name",
			Email:     "a@example.com",
			Workspace: accountdomain.NewWorkspaceID().String(),
		}
	}

	tests := []struct {
		name      string
		edit      func(*UserDocument)
		wantNil   bool
		wantLang  language.Tag
		wantTheme user.Theme
	}{
		{
			name:    "no metadata and no legacy fields",
			edit:    func(*UserDocument) {},
			wantNil: true,
		},
		{
			name: "metadata only",
			edit: func(d *UserDocument) {
				d.Metadata = &UserMetadataDoc{Lang: "ja", Theme: "dark", Website: "https://example.com"}
			},
			wantLang:  language.Japanese,
			wantTheme: user.ThemeDark,
		},
		{
			name: "legacy top-level fields without metadata",
			edit: func(d *UserDocument) {
				d.Lang = "ja"
				d.Theme = "light"
			},
			wantLang:  language.Japanese,
			wantTheme: user.ThemeLight,
		},
		{
			name: "empty metadata falls back to legacy fields",
			edit: func(d *UserDocument) {
				d.Lang = "ja"
				d.Theme = "dark"
				d.Metadata = &UserMetadataDoc{Website: "https://example.com"}
			},
			wantLang:  language.Japanese,
			wantTheme: user.ThemeDark,
		},
		{
			name: "metadata wins over legacy fields",
			edit: func(d *UserDocument) {
				d.Lang = "ja"
				d.Theme = "light"
				d.Metadata = &UserMetadataDoc{Lang: "en", Theme: "dark"}
			},
			wantLang:  language.English,
			wantTheme: user.ThemeDark,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := base()
			tt.edit(&d)

			u, err := d.Model()
			require.NoError(t, err)

			if tt.wantNil {
				assert.Nil(t, u.Metadata())
				return
			}
			require.NotNil(t, u.Metadata())
			assert.Equal(t, tt.wantLang, u.Metadata().Lang())
			assert.Equal(t, tt.wantTheme, u.Metadata().Theme())
		})
	}
}

func TestNewUser_RoundTripsLegacyFieldsIntoMetadata(t *testing.T) {
	d := UserDocument{
		ID:        accountdomain.NewUserID().String(),
		Name:      "name",
		Email:     "a@example.com",
		Workspace: accountdomain.NewWorkspaceID().String(),
		Lang:      "ja",
		Theme:     "dark",
	}

	u, err := d.Model()
	require.NoError(t, err)

	saved, _ := NewUser(u)
	require.NotNil(t, saved.Metadata)
	assert.Equal(t, "ja", saved.Metadata.Lang)
	assert.Equal(t, "dark", saved.Metadata.Theme)
}
