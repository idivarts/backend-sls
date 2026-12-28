package trendlyapis

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"time"
	"unicode"

	stream_chat "github.com/GetStream/stream-chat-go/v5"
	"github.com/aws/aws-sdk-go/aws"
	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/firebase/fauth"
	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
	"github.com/idivarts/backend-sls/pkg/streamchat"
)

func ChatAuth(c *gin.Context) {
	userId, b := middlewares.GetUserId(c)
	if !b {
		c.JSON(http.StatusBadRequest, gin.H{"message": "User not found"})
		return
	}

	isManager := false
	if middlewares.GetUserType(c) == "manager" {
		isManager = true
	}

	userObject := middlewares.GetUserObject(c)

	name, _ := userObject["name"].(string)
	profileImage, _ := userObject["profileImage"].(string)
	// Upsert user to the stream chat
	_, err := streamchat.CreateOrUpdateUser(streamchat.User{
		ID:        userId,
		Name:      name,
		Image:     profileImage,
		IsManager: isManager,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "Error in creating/updating user in chat", "error": err.Error()})
		return
	}
	if !isManager {
		user := trendlymodels.User{}
		err = user.Get(userId)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "Error in getting user", "error": err.Error()})
			return
		}
		if user.CreationTime == nil {
			fUser, err := fauth.Client.GetUser(context.Background(), userId)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"message": "Error in getting user", "error": err.Error()})
				return
			}
			user.CreationTime = aws.Int64(fUser.UserMetadata.CreationTimestamp)
		}
		user.LastUseTime = aws.Int64(time.Now().UnixMilli())
		if user.PrimarySocial != nil && *user.PrimarySocial != "" {
			// Get the user's primary social media account
			primarySocial := userObject["primarySocial"].(string)
			social := trendlymodels.Socials{}
			err := social.Get(userId, primarySocial)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"message": "Error in getting primary social media account", "error": err.Error()})
				return
			}

			if social.FBProfile != nil {
				user.Backend = &trendlymodels.BackendData{
					Followers:  aws.Int64(int64(social.FBProfile.FollowersCount)),
					Reach:      aws.Int64(0),
					Engagement: aws.Int64(0),
					Rating:     aws.Int64(5),
				}
			}
			if social.InstaProfile != nil {
				user.Backend = &trendlymodels.BackendData{
					Followers:  aws.Int64(int64(social.InstaProfile.FollowersCount)),
					Reach:      aws.Int64(0),
					Engagement: aws.Int64(0),
					Rating:     aws.Int64(5),
				}
			}

		} else if userObject["backend"] == nil {
			user.Backend = &trendlymodels.BackendData{
				Followers:  aws.Int64(0),
				Reach:      aws.Int64(0),
				Engagement: aws.Int64(0),
				Rating:     aws.Int64(5),
			}
		}
		_, err = user.Insert(userId)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "Error in updating user", "error": err.Error()})
			return
		}
	}

	updateContact(isManager, userId, userObject)

	c.JSON(http.StatusOK, gin.H{"message": "Chat Authentication successful"})
}

func ChatConnect(c *gin.Context) {
	userId, b := middlewares.GetUserId(c)
	if !b {
		c.JSON(http.StatusBadRequest, gin.H{"message": "User not found"})
		return
	}

	userObject := middlewares.GetUserObject(c)
	isManager := false
	if middlewares.GetUserType(c) == "manager" {
		isManager = true
	}

	// THE GATE COMES FIRST, BEFORE ANY WORK.
	//
	// `isChatConnected` is set exactly once per account, by CreateChannel, when
	// that account first gets a channel. It is a Stream Chat BILLING control:
	// upserting a user and minting them a token is what makes them a monthly
	// active user there, so an account with no channels must not be connected
	// just because it opened the app. This refusal is therefore correct and
	// permanent for such an account — not a transient failure to retry. On dev
	// it is the answer for 301 of 310 managers and 6,400 of 6,492 users.
	//
	// `updateContact` used to run ABOVE this check. It is a SendGrid marketing
	// -contact upsert over the network: ~1.3s per call. So every refusal — the
	// overwhelming majority of calls — paid for a CRM write before declining,
	// and a client that retried turned that into sustained paid load (7,619
	// calls in 102 minutes on dev, peaking at 323/min). The contact is still
	// synced on every app boot by /chat/auth, which calls updateContact
	// unconditionally; nothing is lost by not repeating it here.
	//
	// `reason` lets a client tell this apart from a transient failure and stop
	// asking. See trendly-brands contexts/chat-context.provider.tsx.
	if userObject["isChatConnected"] != true {
		c.JSON(http.StatusBadRequest, gin.H{"message": "Chat not connected", "reason": "no_chat"})
		return
	}

	updateContact(isManager, userId, userObject)

	name, _ := userObject["name"].(string)
	profileImage, _ := userObject["profileImage"].(string)
	// Upsert user to the stream chat
	_, err := streamchat.CreateOrUpdateUser(streamchat.User{
		ID:        userId,
		Name:      name,
		Image:     profileImage,
		IsManager: isManager,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "Error in creating/updating user in chat", "error": err.Error()})
		return
	}

	token, err := streamchat.CreateToken(userId)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "Error in creating token", "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Chat Connected", "token": token})
}

// GenerateKey converts a string to a valid key and appends a random 5-digit number,
// ensuring the total length does not exceed 150 characters.
func GenerateKey(namePtr *string) string {
	if namePtr == nil {
		return ""
	}

	// Replace spaces with dashes and convert to lowercase
	name := strings.ToLower(strings.ReplaceAll(*namePtr, " ", "-"))

	// Remove invalid characters (keep only lowercase letters and dashes)
	validKey := strings.Builder{}
	for _, char := range name {
		if unicode.IsLower(char) || char == '-' {
			validKey.WriteRune(char)
		}
	}

	// Generate a random 5-digit number
	randomNumber := rand.Intn(90000) + 10000 // Ensures a 5-digit number
	randomSuffix := fmt.Sprintf("-%d", randomNumber)

	// Ensure the key does not exceed 60 characters
	// Subtract the length of the random suffix to determine max length for validKey
	maxKeyLength := 60 - len(randomSuffix)
	key := validKey.String()

	if len(key) > maxKeyLength {
		key = key[:maxKeyLength] // Truncate to fit within the limit
	}

	// Append the random number to the key
	return key + randomSuffix
}

// ICreateChannel includes both json binding
type ICreateChannel struct {
	Name            *string `json:"name,omitempty"`
	UserID          string  `json:"userId" binding:"required"`
	CollaborationID string  `json:"collaborationId" binding:"required"`
}

type ChannelReturn struct {
	Channel  stream_chat.Channel
	Contract trendlymodels.Contract
}

func CreateChannel(managerId string, req ICreateChannel) (*ChannelReturn, error) {
	if req.UserID == managerId {
		return nil, errors.New("user-matches-manager-id")
	}

	collabObj, err := firestoredb.Client.Collection("collaborations").Doc(req.CollaborationID).Get(context.Background())
	if err != nil {
		return nil, err
	}
	collabMap := collabObj.Data()

	err = (&trendlymodels.Contract{}).GetByCollab(req.CollaborationID, req.UserID)
	// _, err = firestoredb.Client.Collection("contracts").Where("collaborationId", "==", req.CollaborationID).Where("userId", "==", req.UserID).Documents(context.Background()).Next()
	if err == nil {
		return nil, errors.New("contract already exists")
	}

	userIDs := []string{managerId, req.UserID}

	// Before creating channel make sure all users has isChatConnected true
	for _, id := range userIDs {

		var uObj map[string]interface{}
		isManager := false
		user, err := firestoredb.Client.Collection("users").Doc(id).Get(context.Background())
		if err != nil {
			manager, err2 := firestoredb.Client.Collection("managers").Doc(id).Get(context.Background())
			if err2 != nil {
				// c.JSON(http.StatusBadRequest, gin.H{"message": "Error in getting user and/or manager", "error1": err.Error(), "error2": err2.Error()})
				return nil, err2
			}
			uObj = manager.Data()
			isManager = true
		} else {
			uObj = user.Data()
		}

		name, _ := uObj["name"].(string)
		profileImage, _ := uObj["profileImage"].(string)

		if uObj["isChatConnected"] != true {
			_, err := streamchat.CreateOrUpdateUser(streamchat.User{
				ID:        id,
				Name:      name,
				Image:     profileImage,
				IsManager: isManager,
			})
			if err != nil {
				// c.JSON(http.StatusBadRequest, gin.H{"message": "Error in creating/updating user in chat", "error": err.Error()})
				return nil, err
			}
			uObj["isChatConnected"] = true
			if isManager {
				_, err := firestoredb.Client.Collection("managers").Doc(id).Set(context.Background(), uObj)
				if err != nil {
					// c.JSON(http.StatusBadRequest, gin.H{"message": "Error in updating manager", "error": err.Error()})
					return nil, err
				}
			} else {
				_, err := firestoredb.Client.Collection("users").Doc(id).Set(context.Background(), uObj)
				if err != nil {
					// c.JSON(http.StatusBadRequest, gin.H{"message": "Error in updating user", "error": err.Error()})
					return nil, err
				}
			}
		}
	}

	contractId := GenerateKey(req.Name)
	extraData := map[string]interface{}{
		"collaborationId": req.CollaborationID,
		"contractId":      contractId,
	}
	// if req.Name != nil {
	// 	extraData["name"] = req.Name
	// }
	res, err := streamchat.Client.CreateChannel(context.Background(), "messaging", contractId, managerId, &stream_chat.ChannelRequest{
		Members:   userIDs,
		ExtraData: extraData,
	})
	if err != nil {
		// c.JSON(http.StatusBadRequest, gin.H{"message": "Error in creating channel", "error": err.Error()})
		return nil, err
	}

	contract := trendlymodels.Contract{
		UserID:          req.UserID,
		ManagerID:       managerId,
		CollaborationID: req.CollaborationID,
		StreamChannelID: res.Channel.ID,
		BrandID:         collabMap["brandId"].(string),
		Status:          trendlymodels.ContractStatusPending,
		ContractTimestamp: trendlymodels.ContractTimestamp{
			StartedOn: time.Now().UnixMilli(),
			EndedOn:   nil,
		},
		Activity: []trendlymodels.Activity{},
	}
	if contractId != "" {
		err = contract.Update(contractId)
		if err != nil {
			// c.JSON(http.StatusBadRequest, gin.H{"message": "Error in creating contract", "error": err.Error()})
			return nil, err
		}
	}

	return &ChannelReturn{
		Contract: contract,
		Channel:  *res.Channel,
	}, nil
}
