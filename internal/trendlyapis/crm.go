package trendlyapis

import (
	"encoding/json"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/crm"
	"github.com/idivarts/backend-sls/pkg/hubspot"
	"github.com/idivarts/backend-sls/pkg/mysendgrid"
)

func updateContact(isManager bool, userId string, userObject map[string]interface{}) error {
	jsonBody, err := json.Marshal(userObject)
	if err != nil {
		return err
	}
	if !isManager {
		user := trendlymodels.User{}
		err = json.Unmarshal(jsonBody, &user)
		if err != nil {
			return err
		}

		if user.Email != nil && *user.Email != "" {
			phone := ""
			pCent := 0
			if user.PhoneNumber != nil {
				phone = *user.PhoneNumber
			}
			if user.Profile != nil {
				pCent = *user.Profile.CompletionPercentage
			}
			socialUrl := ""
			if user.PrimarySocial != nil {
				social := trendlymodels.Socials{}
				err = social.Get(userId, *user.PrimarySocial)
				if err != nil {
					return err
				}
				if social.IsInstagram {
					socialUrl = "https://www.instagram.com/" + social.InstaProfile.Username
				} else {
					socialUrl = "https://www.facebook.com/" + social.FBProfile.ID
				}
			}
			contacts := []crm.ContactDetails{{
				Email:             *user.Email,
				Name:              user.Name,
				Phone:             phone,
				IsManager:         false,
				ProfileCompletion: pCent,
				LastActivityTime:  aws.Int64(time.Now().UnixMilli()),
				CreationTime:      user.CreationTime,
				SocialLink:        socialUrl,
			}}
			// go hubspot.CreateOrUpdateContacts(contacts)
			err := mysendgrid.CreateOrUpdateContacts(contacts)
			if err != nil {
				return err
			}
		}
	} else {
		manager := trendlymodels.Manager{}
		err = json.Unmarshal(jsonBody, &manager)
		if err != nil {
			return err
		}

		brand, _ := trendlymodels.GetMyFirstBrand(userId)
		brandName := ""
		if brand != nil {
			brandName = brand.Name
		}

		contacts := []crm.ContactDetails{{
			Email:            manager.Email,
			Name:             manager.Name,
			IsManager:        true,
			CompanyName:      brandName, // Currenly its difficult to fetch the company name
			LastActivityTime: aws.Int64(time.Now().UnixMilli()),
			CreationTime:     aws.Int64(manager.CreationTime),
		}}
		// `brand` is nil whenever GetMyFirstBrand found no membership — which
		// is why brandName is guarded above. These two were not, so a manager
		// with no brand would panic here on a nil dereference. LATENT, not
		// observed: dev logged 0 panics and 0 500s on /chat/auth over 3h, so
		// every manager reaching it currently has a brand. Guarded anyway —
		// this is the path every manager hits on every app boot, and the
		// name above already treats nil as reachable.
		if brand != nil && brand.Profile != nil {
			if brand.Profile.PhoneNumber != nil {
				contacts[0].Phone = *brand.Profile.PhoneNumber
			}
			if brand.Profile.Website != nil {
				contacts[0].SocialLink = *brand.Profile.Website
			}
		}

		go hubspot.CreateOrUpdateContacts(contacts)
		err = mysendgrid.CreateOrUpdateContacts(contacts)
		if err != nil {
			return err
		}
	}
	return nil
}
