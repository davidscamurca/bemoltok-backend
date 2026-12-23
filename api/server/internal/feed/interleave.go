package feed

func interleaveFeed(products []FeedItem, posts []eligiblePost, gap int) []FeedItem {
	if gap < 1 {
		gap = feedDefaultPostGap
	}
	if len(products) == 0 {
		return nil
	}
	postIdx := 0
	out := make([]FeedItem, 0, len(products)+len(posts))
	productsSincePost := 0
	var lastAuthor, lastPostProduct string

	for _, prod := range products {
		out = append(out, prod)
		productsSincePost++
		if postIdx >= len(posts) || productsSincePost < gap {
			continue
		}
		pick := -1
		for i := postIdx; i < len(posts); i++ {
			c := posts[i]
			if lastAuthor != "" && c.doc.UID == lastAuthor {
				continue
			}
			if lastPostProduct != "" && c.doc.ProductID == lastPostProduct {
				continue
			}
			pick = i
			break
		}
		if pick < 0 {
			pick = postIdx
		}
		if pick >= len(posts) {
			continue
		}
		chosen := posts[pick]
		posts[pick], posts[postIdx] = posts[postIdx], posts[pick]
		out = append(out, FeedItem{
			Type: "post", PostID: chosen.doc.ID, AuthorUID: chosen.doc.UID,
			AuthorLabel: chosen.authorLabel, ProductID: chosen.doc.ProductID,
			Caption: chosen.doc.Caption, PostType: chosen.doc.Type,
			MediaURLs: chosen.mediaURLs, PublishedAt: chosen.doc.PublishedAt,
			Eligibility: chosen.eligibility, ProductSnapshot: chosen.snapshot,
		})
		lastAuthor = chosen.doc.UID
		lastPostProduct = chosen.doc.ProductID
		postIdx++
		productsSincePost = 0
	}
	return out
}
